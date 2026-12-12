package jobs

import "regexp"

// terminalEscapes are the escape sequences a terminal reads rather than shows: a control sequence, such as a colour's
// or a cursor move's, an operating system command, such as a window title's, and the two-byte escapes.
var terminalEscapes = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\^_]`)

// Plain is text without the escape sequences a terminal reads as colours and cursor moves, which a command
// writes into its pod's log: what a page, or a delivery's reason, shows of it.
func Plain(text []byte) []byte {
	return terminalEscapes.ReplaceAll(text, nil)
}
