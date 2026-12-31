package proxy

import (
	"context"
	"strings"
	"unicode"
)

// maxLine limits one console line, because a server name or a path can be long.
const maxLine = 300

// Console receives what the player can see: one line for each call, without a line end.
// The line is printable, has at most 303 characters and never has a query string.
// Several goroutines call Log at the same time.
type Console interface{ Log(line string) }

// log writes one line, unless the server stops. The failures that a stop causes tell the
// player nothing.
func log(ctx context.Context, console Console, line string) {
	if ctx.Err() == nil {
		console.Log(clean(line))
	}
}

// clean makes one printable line of text that can come from the network.
func clean(text string) string {
	var out strings.Builder
	count := 0
	for _, char := range text {
		if count == maxLine {
			out.WriteString("...")
			break
		}
		if !unicode.IsPrint(char) {
			char = '?'
		}
		out.WriteRune(char)
		count++
	}
	return out.String()
}
