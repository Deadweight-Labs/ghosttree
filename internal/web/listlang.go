package web

import (
	"slices"
	"strings"
	"time"

	"github.com/Deadweight-Labs/ghosttree/internal/query"
)

// The search field of a list and its filter buttons are one thing (REQ-842): the
// buttons are links that write a qualifier into the text of the field, and the
// text is what the list is made from. The language is internal/query; a list
// names the qualifiers it has a filter for (listSpec) and the words of is: that
// are its own states ("open", "closed", for a knowledge list also "retired").
// What the list does not understand is not dropped: it comes back in Problems
// and the page says so in a banner, instead of an empty list that looks valid.

// listSpec says what one list understands.
type listSpec struct {
	// Keys are the qualifiers besides is: that the list filters by.
	Keys []string
	// States are the words of is: that pick a state of this list; the first is
	// the one a list opens with. Other words of is: (staged, a kind) go to the
	// query as they are.
	States []string
	// Closes are words of is: that only exist in the last state (a retired
	// entry is a closed one): they pick that state and stay in the text.
	Closes []string
	// Allowed lists the values a key may have (key "is" for the words of is:
	// beyond States and Closes). A value outside it is a problem, not an empty
	// list. A key without an entry takes any value.
	Allowed map[string][]string
	// Aliases name a state of the list by another word: is:open is is:active for
	// a feature. The written word stays in the text; the list reads the state.
	Aliases map[string]string
}

// listLine is a search text read for one list.
type listLine struct {
	Raw string
	// Q holds the free text and every qualifier except the states of the list.
	Q query.Query
	// State is the state the list shows, one of spec.States.
	State string
	// Problems are the words the list did not understand, as written.
	Problems []string
	spec     listSpec
}

// parseListLine reads the text of a list's search field.
func parseListLine(raw string, spec listSpec, now time.Time) listLine {
	ll := listLine{Raw: raw, spec: spec}
	if len(spec.States) > 0 {
		ll.State = spec.States[0]
	}
	rest := raw
	var q query.Query
	for range 24 {
		parsed, err := query.Parse(rest, now)
		if err == nil {
			q = parsed
			break
		}
		qe, ok := err.(*query.Error)
		if !ok || qe.Token == "" || !strings.Contains(rest, qe.Token) {
			// Nothing to cut out: the whole text counts as free text.
			ll.Problems = append(ll.Problems, strings.TrimSpace(rest))
			rest = ""
			continue
		}
		ll.Problems = append(ll.Problems, qe.Token)
		rest = strings.Join(slices.DeleteFunc(strings.Fields(rest), func(w string) bool { return w == qe.Token }), " ")
	}
	var kept []query.Term
	for _, t := range q.Terms {
		raw := t.Key + ":" + t.Raw
		if t.Neg {
			raw = "-" + raw
		}
		if t.Key == query.KeyIs {
			var other []string
			for _, v := range t.Values {
				if to, ok := spec.Aliases[v]; ok {
					v = to
				}
				if slices.Contains(spec.States, v) {
					if t.Neg {
						ll.Problems = append(ll.Problems, raw)
						continue
					}
					ll.State = v
					continue
				}
				if slices.Contains(spec.Closes, v) && !t.Neg && len(spec.States) > 1 {
					ll.State = spec.States[len(spec.States)-1]
					other = append(other, v)
					continue
				}
				if allowed, ok := spec.Allowed["is"]; ok && !slices.Contains(allowed, v) {
					ll.Problems = append(ll.Problems, "is:"+v)
					continue
				}
				other = append(other, v)
			}
			if len(other) > 0 {
				t.Values = other
				kept = append(kept, t)
			}
			continue
		}
		if !slices.Contains(spec.Keys, t.Key) {
			ll.Problems = append(ll.Problems, raw)
			continue
		}
		if allowed, ok := spec.Allowed[t.Key]; ok {
			bad := false
			for _, v := range t.Values {
				if !slices.Contains(allowed, strings.ToLower(v)) {
					ll.Problems = append(ll.Problems, t.Key+":"+quoteQualifier(v))
					bad = true
				}
			}
			if bad {
				continue
			}
		}
		kept = append(kept, t)
	}
	ll.Q = query.Query{Text: q.Text, Terms: kept}
	return ll
}

// Values are the positive alternatives of a qualifier, as written (lower case
// for the keys that ignore case).
func (ll listLine) Values(key string) []string {
	var out []string
	for _, t := range ll.Q.Terms {
		if t.Key == key && !t.Neg {
			out = append(out, t.Values...)
		}
	}
	return out
}

// Value is the first positive alternative of a qualifier, or "".
func (ll listLine) Value(key string) string {
	if v := ll.Values(key); len(v) > 0 {
		return v[0]
	}
	return ""
}

// Narrowed says whether the text does more than pick a state.
func (ll listLine) Narrowed() bool { return ll.Q.Text != "" || len(ll.Q.Terms) > 0 }

// Href is the address of the list with the given text in its search field.
func listHref(base, text string) string {
	if text = strings.TrimSpace(text); text == "" {
		return base
	}
	return pathWith(base, "q", text)
}

// stateHref is the text with the state replaced: the link of a state tab.
func (ll listLine) stateHref(base, state string) string {
	words := append(slices.Clone(ll.spec.States), ll.spec.Closes...)
	for alias := range ll.spec.Aliases {
		words = append(words, alias)
	}
	return listHref(base, withQualifier(ll.Raw, dropIs(words...), "is:"+state))
}

// keyHref is the text with one qualifier set (value "" removes it): the link of
// an item of a filter menu.
func (ll listLine) keyHref(base, key, value string) string {
	add := ""
	if value != "" {
		add = key + ":" + quoteQualifier(value)
	}
	return listHref(base, withQualifier(ll.Raw, dropKey(key), add))
}

// cutRunes cuts a text to n characters without splitting one.
func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// foldParam adds an old URL parameter to the search text as key:value (quoted
// when it has a space), unless the text already has the key.
func foldParam(line, key, val string) string {
	val = strings.TrimSpace(val)
	if val == "" || strings.ContainsAny(val, "\"\n\r") || strings.Contains(" "+strings.ToLower(line), " "+key+":") || strings.Contains(strings.ToLower(line), " -"+key+":") {
		return line
	}
	return strings.TrimSpace(line + " " + key + ":" + quoteQualifier(val))
}

// quoteQualifier quotes a value that has a space, as the language wants it.
func quoteQualifier(v string) string {
	if strings.ContainsAny(v, " \t") {
		return `"` + v + `"`
	}
	return v
}

// isHref is the text with the words of group (the values of is: a menu offers)
// replaced by one value; "" removes them.
func (ll listLine) isHref(base string, group []string, value string) string {
	add := ""
	if value != "" {
		add = "is:" + value
	}
	return listHref(base, withQualifier(ll.Raw, dropIs(group...), add))
}

// isMenu is a filter menu over words of is: (the levels of trust of knowledge).
func (ll listLine) isMenu(base, label, anyLabel string, choices []listChoice) issueMenu {
	var group []string
	for _, c := range choices {
		group = append(group, c.Value)
	}
	cur := ""
	for _, v := range ll.Values(query.KeyIs) {
		if slices.Contains(group, v) {
			cur = v
		}
	}
	m := issueMenu{Label: label, Active: cur != ""}
	m.Items = append(m.Items, issueMenuItem{Label: anyLabel, Href: ll.isHref(base, group, ""), Current: cur == ""})
	for _, c := range choices {
		m.Items = append(m.Items, issueMenuItem{Label: c.Label, Href: ll.isHref(base, group, c.Value), Current: cur == c.Value})
	}
	return m
}

// listChoice is one item of a filter menu: the value written into the text and
// the words shown.
type listChoice struct{ Value, Label string }

// keyMenu is a filter menu for one qualifier: "any" first, then the choices, each
// a link that writes the qualifier into the text. The current value shows as
// chosen even if it is not among the choices (a typed value stays visible).
func (ll listLine) keyMenu(base, key, label, anyLabel string, choices []listChoice) issueMenu {
	cur := ll.Value(key)
	m := issueMenu{Label: label, Active: cur != ""}
	m.Items = append(m.Items, issueMenuItem{Label: anyLabel, Href: ll.keyHref(base, key, ""), Current: cur == ""})
	seen := false
	for _, c := range choices {
		on := strings.EqualFold(c.Value, cur)
		seen = seen || on
		m.Items = append(m.Items, issueMenuItem{Label: c.Label, Href: ll.keyHref(base, key, c.Value), Current: on})
	}
	if cur != "" && !seen {
		m.Items = append(m.Items, issueMenuItem{Label: cur, Href: ll.keyHref(base, key, cur), Current: true})
	}
	return m
}
