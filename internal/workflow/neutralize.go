package workflow

import "regexp"

// Text of strangers (a diff, a commit message, a title, what a session said, a
// page) must not be able to close a tag the machine wrote around it and open one
// of its own: that would let it write what looks like the machine's own text in
// the prompt. Two functions, one list of tags each, since the machine's own tags
// stand in the values too.

// shellTag finds the shell of the inputs inside the text of an input: <input>,
// </input>, <inputs>, </inputs>, with a slash or blanks in any place and in any
// case.
var shellTag = regexp.MustCompile(`(?i)<(\s*/?\s*inputs?\b)`)

// textTag finds every tag the machine writes around text: the shell, the
// requests of the review scope, the sessions, the research and the roles.
var textTag = regexp.MustCompile(`(?i)<(\s*/?\s*(?:inputs?|requests?|sessions?|research|system|user|assistant|task|instruction)\b)`)

// neutralizeInput makes the shell of the inputs unbreakable: it is applied to
// every value of an input when the inputs are written (renderInputs), where the
// machine's own inner tags (<session>, <request>) stand and must stay.
func neutralizeInput(s string) string { return shellTag.ReplaceAllString(s, "&lt;$1") }

// neutralizeText is for a piece of foreign text that is put INTO a value next to
// the machine's own tags (a title, a criterion, a message): every known tag in it
// is made harmless.
func neutralizeText(s string) string { return textTag.ReplaceAllString(s, "&lt;$1") }
