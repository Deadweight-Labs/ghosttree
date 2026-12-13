package web

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/knref"
	"github.com/Deadweight-Labs/ghosttree/internal/store"
)

// lang ist die Sprache einer Antwort. Sie wird je Request aufgelöst (langFor)
// und durch Ansichten und Vorlagen gereicht; es gibt keine globale Variable.
type lang string

const (
	langEN lang = "en"
	langDE lang = "de"
)

// catalogs sind die Textkataloge je Sprache; beide werden nur gelesen.
var catalogs = map[lang]map[string]string{langEN: messages, langDE: messagesDE}

// ParseLanguage macht aus einer Einstellung eine Sprache. Leer heißt Englisch,
// alles außer en und de ist ein Fehler.
func ParseLanguage(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "en":
		return string(langEN), nil
	case "de":
		return string(langDE), nil
	}
	return "", fmt.Errorf("unknown language %q (use en or de)", s)
}

// WithLanguage stellt die Sprache der Oberfläche ein (en oder de). Leer heißt:
// keine Servereinstellung, dann entscheiden die Person und der Browser.
func WithLanguage(s string) Option {
	return func(a *app) {
		if strings.TrimSpace(s) == "" {
			a.language = ""
			return
		}
		v, err := ParseLanguage(s)
		if err != nil {
			panic("language: " + err.Error())
		}
		a.language = lang(v)
	}
}

// langCookie hält die Wahl des Umschalters für Seiten ohne Anmeldung (Login,
// Beitritt). Wer angemeldet ist, hat die Wahl am Konto; das Cookie bleibt trotzdem
// gesetzt, damit die Anmeldeseite danach dieselbe Sprache zeigt.
const langCookie = "gt_lang"

const langCookieTTL = 365 * 24 * 60 * 60

// langKey trägt die einmal aufgelöste Sprache einer angemeldeten Anfrage im
// Kontext: ein Handler fragt langFor oft, die Wahl der Person liegt aber im Store.
type langKey struct{}

// parseChoice macht aus "en" oder "de" eine Sprache, alles andere ist keine Wahl.
func parseChoice(s string) (lang, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case store.LanguageEN:
		return langEN, true
	case store.LanguageDE:
		return langDE, true
	}
	return "", false
}

// acceptLanguage liest Accept-Language und nimmt die bevorzugte der beiden
// Sprachen der Oberfläche; andere Sprachen in der Liste werden übersprungen.
func acceptLanguage(r *http.Request) (lang, bool) {
	type cand struct {
		l lang
		q float64
		i int
	}
	var found []cand
	for i, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		primary, _, _ := strings.Cut(strings.TrimSpace(tag), "-")
		l, ok := parseChoice(primary)
		if !ok {
			continue
		}
		q := 1.0
		if v, ok := strings.CutPrefix(strings.ReplaceAll(strings.TrimSpace(params), " ", ""), "q="); ok {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				q = f
			}
		}
		if q > 0 {
			found = append(found, cand{l, q, i})
		}
	}
	if len(found) == 0 {
		return "", false
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].q > found[j].q })
	return found[0].l, true
}

// langFor löst die Sprache eines Requests auf.
//
// Angemeldet: Wahl der Person, dann Servereinstellung (GHOSTTREE_LANGUAGE), dann
// Accept-Language, dann Englisch. Ohne Anmeldung (Login, Beitritt): Cookie des
// Umschalters, dann Accept-Language, dann Servereinstellung, dann Englisch.
func (a *app) langFor(r *http.Request) lang {
	if l, ok := r.Context().Value(langKey{}).(lang); ok {
		return l
	}
	return a.resolveLang(r, browserPrincipal(r).ID)
}

// resolveLang is langFor for a known account ("" = nobody signed in).
func (a *app) resolveLang(r *http.Request, accountID string) lang {
	if accountID != "" {
		if l, ok := parseChoice(a.store.AccountLanguage(accountID)); ok {
			return l
		}
		if a.language != "" {
			return a.language
		}
		if l, ok := acceptLanguage(r); ok {
			return l
		}
		return langEN
	}
	if c, err := r.Cookie(langCookie); err == nil {
		if l, ok := parseChoice(c.Value); ok {
			return l
		}
	}
	if l, ok := acceptLanguage(r); ok {
		return l
	}
	if a.language != "" {
		return a.language
	}
	return langEN
}

// withLang resolves the language of a signed-in request once and keeps it in the
// context of the request.
func (a *app) withLang(r *http.Request, accountID string) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), langKey{}, a.resolveLang(r, accountID)))
}

// msg liefert den Text zu einem Schlüssel in dieser Sprache. Fehlt er im Katalog,
// gilt der englische Text; fehlt er auch dort, kommt der Schlüssel zurück, damit
// ein Tippfehler sichtbar wird statt leer zu bleiben.
func (l lang) msg(key string, args ...any) string {
	text, ok := catalogs[l][key]
	if !ok {
		if text, ok = messages[key]; !ok {
			return key
		}
	}
	if len(args) == 0 {
		return text
	}
	if one, ok := l.singular(key, args[0]); ok {
		if !strings.Contains(one, "%") {
			return one
		}
		text = one
	}
	return fmt.Sprintf(text, args...)
}

// singular is the text of key for exactly one thing, if the catalog has one under
// key+"_one": "1 Token" instead of "1 Tokens". The first argument is the count.
func (l lang) singular(key string, first any) (string, bool) {
	switch n := first.(type) {
	case int:
		if n != 1 {
			return "", false
		}
	case int64:
		if n != 1 {
			return "", false
		}
	default:
		return "", false
	}
	text, ok := catalogs[l][key+"_one"]
	return text, ok
}

var (
	monthsDE   = [...]string{"Jan", "Feb", "Mär", "Apr", "Mai", "Jun", "Jul", "Aug", "Sep", "Okt", "Nov", "Dez"}
	weekdaysDE = [...]string{"So", "Mo", "Di", "Mi", "Do", "Fr", "Sa"}
)

// Date schreibt ein Datum kurz: "2 Jan" bzw. "2. Jan", mit withYear auch das Jahr.
func (l lang) date(t time.Time, withYear bool) string {
	if l != langDE {
		if withYear {
			return t.Format("2 Jan 2006")
		}
		return t.Format("2 Jan")
	}
	s := fmt.Sprintf("%d. %s", t.Day(), monthsDE[t.Month()-1])
	if withYear {
		s += fmt.Sprintf(" %d", t.Year())
	}
	return s
}

// weekdayName is the short name of a weekday: "Mon" or "Mo".
func (l lang) weekdayName(d time.Weekday) string {
	if l != langDE {
		return d.String()[:3]
	}
	return weekdaysDE[d]
}

// weekdayDate schreibt Wochentag und Datum: "Mon 2 Jan" bzw. "Mo 2. Jan".
func (l lang) weekdayDate(t time.Time) string {
	if l != langDE {
		return t.Format("Mon 2 Jan")
	}
	return weekdaysDE[t.Weekday()] + " " + l.date(t, false)
}

// weekdayYearDate schreibt Wochentag, Datum und Jahr: "Sat 13 Dec 2025" bzw. "Sa 13. Dez 2025".
func (l lang) weekdayYearDate(t time.Time) string {
	if l != langDE {
		return t.Format("Mon 2 Jan 2006")
	}
	return weekdaysDE[t.Weekday()] + " " + l.date(t, true)
}

// dateTime schreibt Datum und Uhrzeit: "2 Jan 15:04" bzw. "2. Jan 15:04".
func (l lang) dateTime(t time.Time) string {
	return l.date(t, false) + " " + t.Format("15:04")
}

// templates parst alle Vorlagen einmal je Sprache; die Hilfsfunktionen der
// Vorlagen sind an ihre Sprache gebunden.
func parseTemplates(l lang) *template.Template {
	return template.Must(template.New("").Funcs(template.FuncMap{
		"t": l.msg,
		// asset is the address of a static file with its content hash (assets.go).
		"asset": assetURL,
		"ago":   func(stamp string) template.HTML { return timeTag(l, stamp) },
		// agot writes a sentence around a time: the text of key has %s where the time goes.
		"agot": func(key, stamp string) template.HTML {
			return sentenceOf(l, key, timeTag(l, stamp))
		},
		// dict builds a map for a partial that needs the page and one row.
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				if k, ok := kv[i].(string); ok {
					m[k] = kv[i+1]
				}
			}
			return m
		},
		// mdblocks and md write the text of a person for the one Markdown renderer
		// (ui-md.js): the blocks it was split into, or the text itself.
		"mdblocks": mdBlocks,
		"md":       mdText,
		"lbl":      func(group, value string) string { return adminLabel(l, group, value) },
		// kn writes the number of a knowledge entry the way text names it: KN-12.
		"kn":   func(n any) string { return knref.Prefix + fmt.Sprint(n) },
		"lang": func() string { return string(l) },
		"lead": func(s string) string { return leadSentence(l, s, 200) },
		// lower writes an agent's name the way the mock does: claude, codex.
		"lower": strings.ToLower,
		// more is how many of n entries are left after the first k.
		"more": func(n, k int) int { return n - k },
	}).Funcs(identityFuncs(l)).Funcs(pillFuncs(l)).ParseFS(files, "templates/*.html"))
}

// pages are parsed when the first one is asked for, not when the package is
// loaded: ctx is one binary, and a hook or a command that never serves a page
// paid for both languages at every start. The server parses them before it
// listens (parsePages), so a broken template still stops it at once.
var pages = map[lang]func() *template.Template{
	langEN: sync.OnceValue(func() *template.Template { return parseTemplates(langEN) }),
	langDE: sync.OnceValue(func() *template.Template { return parseTemplates(langDE) }),
}

func parsePages() {
	for _, parse := range pages {
		parse()
	}
}

func (l lang) page() *template.Template {
	if p, ok := pages[l]; ok {
		return p()
	}
	return pages[langEN]()
}
