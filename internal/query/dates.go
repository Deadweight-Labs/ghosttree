package query

import "strings"

// DateTerm ist ein created:- oder updated:-Qualifier.
type DateTerm struct {
	// Updated: der Zeitpunkt der letzten Änderung, sonst der des Anlegens.
	Updated bool
	Neg     bool
	Spans   []Span
}

// Dates sind die created:- und updated:-Qualifier einer Zeile, alle zu erfüllen.
// Sie gehören in die Abfrage: wer erst danach aussortiert, findet einen alten
// Eintrag nicht mehr, sobald genug jüngere vor ihm stehen.
type Dates []DateTerm

// NoDate steht für einen Zeitpunkt, den eine Art nicht hat: kein Zeitraum trifft ihn.
const NoDate = `''`

// Dates nennt die Zeitqualifier der Zeile, auch die verneinten.
func (q Query) Dates() Dates {
	var out Dates
	for _, t := range q.Terms {
		if t.Key == KeyCreated || t.Key == KeyUpdated {
			out = append(out, DateTerm{Updated: t.Key == KeyUpdated, Neg: t.Neg, Spans: t.Spans})
		}
	}
	return out
}

// Where ist dieselbe Regel wie Match als SQL-Bedingung, zum Anhängen mit AND, leer
// ohne Zeitqualifier. created und updated sind die Spalten der Art; der Ausdruck NoDate
// heißt, die Art kennt den Zeitpunkt nicht.
func (d Dates) Where(created, updated string) (string, []any) {
	var conds []string
	var args []any
	for _, t := range d {
		col := created
		if t.Updated {
			col = updated
		}
		var spans []string
		for _, s := range t.Spans {
			c := col + `<>''`
			if s.From != "" {
				c += ` AND ` + col + `>=?`
				args = append(args, s.From)
			}
			if s.To != "" {
				c += ` AND ` + col + `<=?`
				args = append(args, s.To)
			}
			spans = append(spans, `(`+c+`)`)
		}
		cond := `(` + strings.Join(spans, ` OR `) + `)`
		if t.Neg {
			cond = `NOT ` + cond
		}
		conds = append(conds, cond)
	}
	return strings.Join(conds, ` AND `), args
}
