package web

import (
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The scripts of the interface are tested under node (jstest/*.test.mjs) against
// small pages. The pages are not written by hand where they can come from the
// templates: the fixtures in jstest/fixtures are what the real templates render,
// and this test fails when a template changes so that the script and its test
// would be looking at markup that no longer exists. To accept a change:
//
//	UPDATE_GOLDEN=1 go test -p 1 -run TestJSFixturesAreWhatTheTemplatesRender ./internal/web/
func goldenFixture(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("jstest", "fixtures", name)
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v; write it with UPDATE_GOLDEN=1", err)
	}
	if !bytes.Equal(want, got) {
		t.Errorf("%s differs from what the template renders now; run UPDATE_GOLDEN=1 go test -p 1 -run TestJSFixturesAreWhatTheTemplatesRender ./internal/web/ and check the node tests\n--- fixture\n%s\n--- template\n%s", path, want, got)
	}
}

func TestJSFixturesAreWhatTheTemplatesRender(t *testing.T) {
	// The rows of /ui/search/suggest: an object, a key, a value with a quote in it
	// (html/template writes it as &#34;) and the line that searches for it all.
	var rows bytes.Buffer
	err := langEN.page().ExecuteTemplate(&rows, "searchsuggest", suggestView{Rows: []suggestRow{
		{Kind: "hit", Href: "/ui/x/shell/issues/7", Title: "Fix the deploy", RefKind: "request", RefN: 7},
		{Kind: "hit", Href: "/ui/x/shell/pulls/9", Title: "Deploy script", RefKind: "pr", RefN: 9, PRState: "open"},
		{Kind: "qual", Insert: "is:", Title: "is:", Lead: "State"},
		{Kind: "qual", Insert: "is:open", Title: "is:open"},
		{Kind: "qual", Insert: `branch:"feat/a,b"`, Title: `branch:"feat/a,b"`},
		{Kind: "all", Href: "/ui/search?q=" + url.QueryEscape("deploy is:o"), Mark: "search", Title: langEN.msg("search.suggest_for", "deploy is:o")},
	}})
	if err != nil {
		t.Fatal(err)
	}
	goldenFixture(t, "suggest-rows.html", rows.Bytes())

	// The search field of the header on a repository page, as the layout writes it.
	x := seedExact(t)
	_, page := fetchPage(t, x.Owner, x.Base+"/ui/x/shell")
	field := regexp.MustCompile(`(?s)<div class="hs"><form class="hsf".*?</form></div>`).FindString(page)
	if field == "" || !strings.Contains(field, `data-suggest="/ui/search/suggest"`) || !strings.Contains(field, `data-suggest-project="`+shellProject+`"`) {
		t.Fatalf("the header field is not on the page:\n%.600s", page)
	}
	goldenFixture(t, "suggest-field.html", []byte(field+"\n"))

	// The command palette (REQ-840): the header field and the closed palette as the layout writes them,
	// and the groups of rows /ui/palette sends.
	box := regexp.MustCompile(`(?s)<div class="pal" id="pal".*?</template>\n</div></div>`).FindString(page)
	if box == "" || !strings.Contains(box, `data-palette="/ui/palette"`) || !strings.Contains(box, `data-project="`+shellProject+`"`) {
		t.Fatalf("the palette is not on the page:\n%.600s", page)
	}
	goldenFixture(t, "palette-shell.html", []byte(field+"\n"+box+"\n"))
	var groups bytes.Buffer
	err = langEN.page().ExecuteTemplate(&groups, "palettegroups", paletteView{Groups: []paletteGroup{
		{Label: "Objects", Rows: []paletteRow{{Href: "/ui/requests/7", Title: "Fix the deploy", Lead: "Open", Mark: "issue", ID: "REQ-7"}}},
		{Label: "Pages", Rows: []paletteRow{{Href: "/ui/x/shell/issues", Title: "Issues", Lead: "x/shell", Mark: "issue"}, {Href: "/ui/x/shell/pulls", Title: "Pull requests", Lead: "x/shell", Mark: "pr"}}},
		{Label: "Commands", Rows: []paletteRow{{Href: "/ui/x/shell/issues/new", Title: "New issue", Lead: "x/shell", Mark: "issue"}}},
		{Rows: []paletteRow{{Href: "/ui/search?q=deploy", Title: "Search for “deploy”", Mark: "search"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	goldenFixture(t, "palette-rows.html", groups.Bytes())

	// The filter fields of the issue list and the pull list, as the pages write them.
	for list, path := range map[string]string{"issues": "/ui/x/shell/issues", "pulls": "/ui/x/shell/pulls"} {
		_, page := fetchPage(t, x.Owner, x.Base+path)
		bar := regexp.MustCompile(`(?s)<form class="sbar".*?</form>`).FindString(page)
		if bar == "" || !strings.Contains(bar, `data-suggest-list="`+list+`"`) || !strings.Contains(bar, `data-suggest-project="`+shellProject+`"`) {
			t.Fatalf("the filter field of the %s list is not on the page:\n%.600s", list, page)
		}
		goldenFixture(t, "suggest-list-"+list+".html", []byte(bar+"\n"))
	}

	// The form that takes a picture on the idea, issue and pain pages (REQ-671): the script
	// ui-attach.js finds it by data-attach and sends a pasted or dropped picture through it.
	var attach bytes.Buffer
	if err := langEN.page().ExecuteTemplate(&attach, "attachbox", &attachBox{CanAttach: true, Action: "/ui/pains/7/attach", Owner: "pain", Token: "tok-1"}); err != nil {
		t.Fatal(err)
	}
	goldenFixture(t, "attach-box.html", attach.Bytes())

	// The tile of a picture (REQ-687): its name ATT-n and the button that writes ![description](ATT-n)
	// into a field of the page (static/ui-parts.js).
	var tile bytes.Buffer
	if err := langEN.page().ExecuteTemplate(&tile, "wsimage", attachImage{Src: "/ui/attachments/7", Alt: "The broken button", Desc: "The broken button", ID: 7, W: 40, H: 30}); err != nil {
		t.Fatal(err)
	}
	goldenFixture(t, "attach-tile.html", tile.Bytes())

	// The reply field of a thread and the field of a room (REQ-706): both send with the button .comp-send,
	// and Ctrl+Enter in the field has to find it (static/ui-parts.js).
	for name, thread := range map[string]bool{"thread": true, "room": false} {
		d := &coordRoomDetailView{Room: coordRoomView{Name: "General"}}
		if thread {
			d.Thread = &coordThreadDetailView{CanSetState: true}
			d.Thread.State = "open"
			d.Thread.States = coordStateOptions(langEN, "open")
		}
		var field bytes.Buffer
		if err := langEN.page().ExecuteTemplate(&field, "coord-composer", coordComposerFor(langEN, d, "coord-"+name+"-body", thread)); err != nil {
			t.Fatal(err)
		}
		goldenFixture(t, "coord-composer-"+name+".html", field.Bytes())
	}
}
