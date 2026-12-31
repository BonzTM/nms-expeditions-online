package core

import "encoding/json/jsontext"

// Expedition is a checked expedition file. The four values keep the text of the file,
// so a large integer or 1.10 reaches the game unchanged. Nobody changes an Expedition
// after its creation, so several goroutines can read it at the same time.
type Expedition struct {
	// SeasonID is an integer.
	SeasonID jsontext.Value
	// Hash, StartTimeUTC and EndTimeUTC have the default of 1.1.x when the file does not
	// have them: 99999999, 0 and 0.
	Hash         jsontext.Value
	StartTimeUTC jsontext.Value
	EndTimeUTC   jsontext.Value
	// Body is what the game receives: the file without the byte order mark and without
	// the white space between tokens.
	Body []byte
}
