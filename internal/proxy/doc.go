// Package proxy owns the traffic between the game and its servers: the listener, the
// raw message head, forwarding, and the answers that carry the expedition.
//
// A forwarded message keeps its header lines byte for byte (AC-27). Some rules of
// RFC 9112 and RFC 9110 for proxies are therefore not followed, on purpose:
//
//   - The first line is forwarded with the HTTP version of the sender.
//   - Connection, and the fields that it names, are forwarded.
//   - A 204 answer keeps a Content-Length or Transfer-Encoding line. It has no body, and
//     none is read or written.
//   - A request target may have bytes above ASCII, because curl sends them.
//
// The package is stricter than the RFC in other places. It refuses the absolute form of a
// request target, a repeated length, every transfer coding except one chunked, and an
// escape in the target that net/http cannot decode, such as /100%. The play test (AC-33)
// must look for a refused target: only the game can show that it never sends one.
//
// An answer without a length ends with the connection. crypto/tls reports a connection
// that was cut between two records, without a close_notify, as a normal end. Such an
// answer looks complete, and it gets the Content-Length of the part that arrived.
package proxy
