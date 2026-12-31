package proxy

import (
	"bufio"
	"io"
	"net"
	"time"
)

const (
	// writeSize is the part of a message that has its own write deadline.
	writeSize = 64 << 10
	// firstWrite holds the head and the start of the body, so that they leave together.
	firstWrite = 16 << 10
)

// timedConn gives each read and each write the same time. A peer that makes progress is
// not cut off, and a silent one is.
type timedConn struct {
	net.Conn

	step time.Duration
}

func (c *timedConn) Read(data []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(c.step)); err != nil {
		return 0, err
	}
	return c.Conn.Read(data)
}

func (c *timedConn) Write(data []byte) (written int, err error) {
	for err == nil && written < len(data) {
		if err = c.SetWriteDeadline(time.Now().Add(c.step)); err != nil {
			break
		}
		var n int
		n, err = c.Conn.Write(data[written:min(len(data), written+writeSize)])
		written += n
	}
	return written, err
}

// send writes a message. A small one is one write: with two, the second one can wait for
// the delayed acknowledgement of the first.
func send(conn io.Writer, message io.WriterTo) error {
	w := bufio.NewWriterSize(conn, firstWrite)
	if _, err := message.WriteTo(w); err != nil {
		return err
	}
	return w.Flush()
}
