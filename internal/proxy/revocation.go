package proxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"
)

const (
	// revocationTimeout limits a complete connection.
	revocationTimeout  = 5 * time.Second
	revocationHeadSize = 8 << 10
)

// RevocationConfig is what the server for the revocation list needs. Every field is
// necessary. Do not change the values after the start.
type RevocationConfig struct {
	// Listener accepts plain HTTP. After a successful start the server owns it.
	Listener net.Listener
	// Path is the path of the list, such as /crl/1f. Any other path gets 404.
	Path string
	// List is the revocation list in DER form.
	List    []byte
	Console Console
}

// StartRevocation serves the revocation list until Stop or the end of ctx. After an error
// the listener still belongs to the caller.
func StartRevocation(ctx context.Context, config RevocationConfig) (*Server, error) {
	if config.Listener == nil || config.Path == "" || len(config.List) == 0 || config.Console == nil {
		return nil, errors.New("proxy: the revocation server needs a listener, a path, a list and a console")
	}
	return start(ctx, config.Listener, config.Console, config.serve), nil
}

// serve answers one request. The deadline is absolute, so a slow client cannot hold its
// place.
func (c RevocationConfig) serve(_ context.Context, conn net.Conn) {
	if conn.SetDeadline(time.Now().Add(revocationTimeout)) != nil {
		return
	}
	request, err := http.ReadRequest(bufio.NewReader(io.LimitReader(conn, revocationHeadSize)))
	switch {
	case err != nil:
		sendStatus(conn, http.StatusBadRequest)
	case request.URL.Path != c.Path:
		sendStatus(conn, http.StatusNotFound)
	case request.Method != http.MethodGet:
		sendStatus(conn, http.StatusMethodNotAllowed)
	default:
		c.sendList(conn)
	}
}

func (c RevocationConfig) sendList(conn io.Writer) {
	list := &Response{Body: c.List, head: head{start: "HTTP/1.1 200 OK", fields: []field{
		newField("Content-Type", "application/pkix-crl"),
		newField("Content-Length", strconv.Itoa(len(c.List))),
		newField("Connection", "close"),
	}}}
	_ = send(conn, list) //nolint:errcheck // the client asks again when it wants to
}
