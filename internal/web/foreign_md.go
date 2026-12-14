package web

import (
	"html"
	"regexp"
	"strings"
)

// The text of a bot, a workflow or GitHub often carries HTML: a hidden marker
// (<!-- ... -->), line breaks, links, bold words, a table of <td>. The renderer of
// the page (ui-md.js, and mdBlocks without the script) shows text and reads only
// Markdown, so such a text used to appear with its tags written out. foreignMarkdown
// turns the HTML that has a Markdown meaning into that Markdown and drops the rest
// of the tags, so no tag is ever shown. The result is still text: whatever the
// renderer builds from it is escaped, nothing of it becomes markup.

var (
	htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	// Tags that carry a meaning in Markdown or only structure. <details> and <summary> stay:
	// the renderer reads them as a section that opens and closes.
	htmlBreak    = regexp.MustCompile(`(?i)<br\s*/?>`)
	htmlRule     = regexp.MustCompile(`(?i)<hr\s*/?>`)
	htmlBlockEnd = regexp.MustCompile(`(?i)</(?:p|div|tr|li|h[1-6]|table|ul|ol|blockquote|pre)>`)
	htmlAnchor   = regexp.MustCompile(`(?is)<a\s[^>]*?href\s*=\s*["']([^"']*)["'][^>]*>(.*?)</a>`)
	htmlImage    = regexp.MustCompile(`(?is)<img(?:\s[^>]*)?>`)
	htmlAlt      = regexp.MustCompile(`(?is)\balt\s*=\s*["']([^"']*)["']`)
	htmlStrong   = regexp.MustCompile(`(?is)<(?:b|strong)(?:\s[^>]*)?>(.*?)</(?:b|strong)>`)
	htmlEm       = regexp.MustCompile(`(?is)<(?:i|em)(?:\s[^>]*)?>(.*?)</(?:i|em)>`)
	htmlCode     = regexp.MustCompile(`(?is)<(?:code|kbd|tt)(?:\s[^>]*)?>(.*?)</(?:code|kbd|tt)>`)
	htmlListItem = regexp.MustCompile(`(?i)<li(?:\s[^>]*)?>`)
	htmlCell     = regexp.MustCompile(`(?i)</t[dh]>`)
	// Every other tag of HTML by name. A name followed by ":" (an autolink), a type such as
	// List<String> or a word that is no HTML tag stays as it is.
	htmlTag = regexp.MustCompile(`(?i)</?(?:a|abbr|b|big|blockquote|body|br|caption|center|cite|code|col|colgroup|dd|del|div|dl|dt|em|font|footer|h[1-6]|head|header|hr|html|i|img|input|ins|kbd|li|mark|nav|ol|p|picture|pre|q|s|samp|section|small|source|span|strike|strong|style|sub|sup|table|tbody|td|tfoot|th|thead|tr|tt|u|ul|var|script|iframe|object|embed|svg|form|button|style|link|meta)(?:\s[^<>]*)?/?>`)
	// A line with only <details>, </details> or <summary>…</summary> keeps its tags.
	keepLine = regexp.MustCompile(`(?i)^\s{0,3}(?:<details(?:\s+open)?>|</details>|<summary>.*?</summary>)`)
)

// foreignMarkdown cleans the text of a bot, a workflow or GitHub; fenced code and
// inline code stay exactly as they are.
func foreignMarkdown(s string) string {
	if !strings.Contains(s, "<") && !strings.Contains(s, "&") {
		return s
	}
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	var out []string
	var plain []string
	flush := func() {
		if len(plain) > 0 {
			out = append(out, cleanForeignRun(strings.Join(plain, "\n")))
			plain = nil
		}
	}
	fence := ""
	for _, line := range strings.Split(s, "\n") {
		m := mdFence.FindStringSubmatch(line)
		switch {
		case fence != "":
			out = append(out, line)
			if m != nil && strings.HasPrefix(m[1], fence) && strings.TrimSpace(strings.TrimLeft(line, " ")) == m[1] {
				fence = ""
			}
		case m != nil:
			flush()
			fence = m[1]
			out = append(out, line)
		default:
			plain = append(plain, line)
		}
	}
	flush()
	return strings.Join(out, "\n")
}

// cleanForeignRun cleans a run of lines outside fenced code, comment by comment
// and line by line; the text between backticks is left alone.
func cleanForeignRun(s string) string {
	s = htmlComment.ReplaceAllString(s, "")
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if keepLine.MatchString(line) {
			continue
		}
		parts := strings.Split(line, "`")
		for j := 0; j < len(parts); j += 2 {
			parts[j] = cleanForeignText(parts[j])
		}
		lines[i] = strings.Join(parts, "`")
	}
	out := strings.Join(lines, "\n")
	// A break the tags made can leave blank lines in a row; the Markdown reads one.
	for strings.Contains(out, "\n\n\n") {
		out = strings.ReplaceAll(out, "\n\n\n", "\n\n")
	}
	return out
}

func cleanForeignText(s string) string {
	if !strings.ContainsAny(s, "<&") {
		return s
	}
	s = htmlAnchor.ReplaceAllStringFunc(s, func(m string) string {
		sub := htmlAnchor.FindStringSubmatch(m)
		href, text := strings.TrimSpace(html.UnescapeString(sub[1])), strings.TrimSpace(htmlTag.ReplaceAllString(sub[2], ""))
		if text == "" {
			text = href
		}
		low := strings.ToLower(href)
		if (strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "http://")) && !strings.ContainsAny(href, " ()") {
			return "[" + text + "](" + href + ")"
		}
		return text
	})
	s = htmlImage.ReplaceAllStringFunc(s, func(m string) string {
		if sub := htmlAlt.FindStringSubmatch(m); sub != nil {
			return sub[1]
		}
		return ""
	})
	s = htmlStrong.ReplaceAllString(s, "**$1**")
	s = htmlEm.ReplaceAllString(s, "_${1}_")
	s = htmlCode.ReplaceAllString(s, "`$1`")
	s = htmlListItem.ReplaceAllString(s, "- ")
	s = htmlRule.ReplaceAllString(s, "\n\n---\n\n")
	s = htmlBreak.ReplaceAllString(s, "\n")
	s = htmlCell.ReplaceAllString(s, " ")
	s = htmlBlockEnd.ReplaceAllString(s, "\n")
	s = htmlTag.ReplaceAllString(s, "")
	return html.UnescapeString(s)
}

// isBotAuthor says the text came from something other than a person typing: an
// agent, the gardener, a workflow or the system, or a GitHub bot account.
func isBotAuthor(a actorView, person string) bool {
	return a.Agent || (a.Kind != "" && a.Kind != avHuman) || strings.HasSuffix(strings.ToLower(person), "[bot]")
}
