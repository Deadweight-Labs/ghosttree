// Hilfsprogramm für das PR-Replay: liest TypeScript-Quellen mit dem TypeScript-Compiler (ohne Typauflösung).
//   node tsscan.mjs <typescript-modul> decls <wurzel> <datei>...   exportierte Deklarationen mit Signatur ohne Rumpf
//   node tsscan.mjs <typescript-modul> uses  <wurzel> <datei>...   Importe und Bezeichner der Testdateien
import fs from "node:fs";
import path from "node:path";
import { createRequire } from "node:module";

const [tsModule, mode, root, ...files] = process.argv.slice(2);
const ts = createRequire(import.meta.url)(tsModule);

function parse(rel) {
  const full = path.join(root, rel);
  if (!fs.existsSync(full)) return null;
  const text = fs.readFileSync(full, "utf8");
  const kind = rel.endsWith("x") ? ts.ScriptKind.TSX : ts.ScriptKind.TS;
  return { text, sf: ts.createSourceFile(rel, text, ts.ScriptTarget.Latest, true, kind) };
}

const norm = (s) => s.replace(/\s+/g, " ").trim();
const hasMod = (n, k) => (ts.getCombinedModifierFlags ? !!(ts.getCombinedModifierFlags(n) & k) : false);
const exported = (n) => !!n.modifiers && n.modifiers.some((m) => m.kind === ts.SyntaxKind.ExportKeyword);
const isDefault = (n) => !!n.modifiers && n.modifiers.some((m) => m.kind === ts.SyntaxKind.DefaultKeyword);

// Text eines Knotens bis zum Beginn seines Rumpfes (Funktionen, Methoden, Pfeilfunktionen).
function head(text, node, body) {
  const end = body ? body.getStart() : node.getEnd();
  return norm(text.slice(node.getStart(), end)).replace(/\s*(=>)?\s*$/, (m, a) => (a ? " =>" : ""));
}

function classSig(text, n) {
  const members = [];
  for (const m of n.members) {
    if (m.modifiers && m.modifiers.some((x) => x.kind === ts.SyntaxKind.PrivateKeyword)) continue;
    if (ts.isMethodDeclaration(m) || ts.isConstructorDeclaration(m)) members.push(head(text, m, m.body));
    else if (ts.isPropertyDeclaration(m)) members.push(norm(text.slice(m.getStart(), m.initializer ? m.initializer.getStart() : m.getEnd())).replace(/\s*=\s*$/, ""));
    else if (ts.isGetAccessor(m) || ts.isSetAccessor(m)) members.push(head(text, m, m.body));
  }
  const h = norm(text.slice(n.getStart(), n.members.pos)).replace(/\s*\{\s*$/, "");
  return `${h} { ${members.join("; ")} }`;
}

function decls(rel) {
  const p = parse(rel);
  if (!p) return [];
  const { text, sf } = p;
  const out = [];
  const add = (name, kind, sig, value) => out.push({ file: rel, name, kind, sig, value });
  for (const n of sf.statements) {
    if (ts.isFunctionDeclaration(n) && exported(n)) {
      add(isDefault(n) ? "default" : n.name.text, "func", head(text, n, n.body), true);
    } else if (ts.isClassDeclaration(n) && exported(n)) {
      add(isDefault(n) || !n.name ? "default" : n.name.text, "class", classSig(text, n), true);
    } else if (ts.isVariableStatement(n) && exported(n)) {
      const isConst = (n.declarationList.flags & ts.NodeFlags.Const) !== 0;
      for (const d of n.declarationList.declarations) {
        if (!ts.isIdentifier(d.name)) continue;
        const kw = isConst ? "const" : "let";
        let sig;
        const init = d.initializer;
        if (d.type) sig = `export ${kw} ${d.name.text}: ${norm(d.type.getText(sf))}`;
        else if (init && (ts.isArrowFunction(init) || ts.isFunctionExpression(init))) sig = `export ${kw} ${head(text, d, init.body)}`;
        else if (init) sig = `export ${kw} ${d.name.text} = ${norm(init.getText(sf)).slice(0, 160)}`;
        else sig = `export ${kw} ${d.name.text}`;
        add(d.name.text, "var", sig, true);
      }
    } else if ((ts.isInterfaceDeclaration(n) || ts.isTypeAliasDeclaration(n)) && exported(n)) {
      add(n.name.text, "type", norm(text.slice(n.getStart(), n.getEnd())), false);
    } else if (ts.isEnumDeclaration(n) && exported(n)) {
      add(n.name.text, "enum", norm(text.slice(n.getStart(), n.getEnd())), true);
    } else if (ts.isExportAssignment(n)) {
      add("default", "var", "export default " + norm(n.expression.getText(sf)).slice(0, 160), true);
    } else if (ts.isExportDeclaration(n) && n.exportClause && ts.isNamedExports(n.exportClause)) {
      const from = n.moduleSpecifier ? n.moduleSpecifier.text : "";
      for (const e of n.exportClause.elements) add(e.name.text, "reexport", `export { ${e.propertyName ? e.propertyName.text + " as " : ""}${e.name.text} }${from ? ` from "${from}"` : ""}`, !n.isTypeOnly && !e.isTypeOnly);
    }
  }
  return out;
}

function uses(rel) {
  const p = parse(rel);
  if (!p) return null;
  const { sf } = p;
  const imports = [];
  const idents = new Set();
  const visit = (n) => {
    if (ts.isIdentifier(n)) idents.add(n.text);
    if (ts.isImportDeclaration(n) && ts.isStringLiteral(n.moduleSpecifier)) {
      const c = n.importClause;
      const rec = { spec: n.moduleSpecifier.text, names: [], def: false, ns: false, dynamic: false, typeOnly: !!(c && c.isTypeOnly) };
      if (c) {
        if (c.name) rec.def = true;
        if (c.namedBindings && ts.isNamespaceImport(c.namedBindings)) rec.ns = true;
        if (c.namedBindings && ts.isNamedImports(c.namedBindings)) for (const e of c.namedBindings.elements) rec.names.push((e.propertyName || e.name).text);
      }
      imports.push(rec);
    } else if (ts.isExportDeclaration(n) && n.moduleSpecifier && ts.isStringLiteral(n.moduleSpecifier)) {
      imports.push({ spec: n.moduleSpecifier.text, names: [], def: false, ns: true, dynamic: false, typeOnly: false });
    } else if (ts.isCallExpression(n) && n.arguments.length > 0 && ts.isStringLiteral(n.arguments[0])) {
      const f = n.expression;
      if (f.kind === ts.SyntaxKind.ImportKeyword || (ts.isIdentifier(f) && f.text === "require"))
        imports.push({ spec: n.arguments[0].text, names: [], def: false, ns: true, dynamic: true, typeOnly: false });
    }
    ts.forEachChild(n, visit);
  };
  visit(sf);
  return { file: rel, imports, idents: [...idents].sort() };
}

if (mode === "decls") console.log(JSON.stringify({ decls: files.flatMap(decls) }));
else if (mode === "uses") console.log(JSON.stringify(files.map(uses).filter(Boolean)));
else { console.error("unbekannter Modus " + mode); process.exit(2); }
