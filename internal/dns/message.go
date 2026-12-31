package dns

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
)

// The values of RFC 1035, section 4.1, that this package uses.
const (
	headerSize = 12

	flagReply     = 1 << 15
	flagTruncated = 1 << 9
	flagRecursion = 1 << 8
	maskOperation = 0xF << 11
	maskResult    = 0xF

	typeA     = 1
	typeCNAME = 5
	classIN   = 1
)

// errForeignReply means that a message does not answer the query. Anybody can send such
// a message, so the caller continues to wait for the real reply.
var errForeignReply = errors.New("the message does not answer the query")

// query is a question for the IPv4 addresses of one name.
type query struct {
	id   uint16
	name string // from encodeName
}

func (q query) encode() []byte {
	message := make([]byte, 0, headerSize+len(q.name)+4)
	for _, field := range []uint16{q.id, flagRecursion, 1, 0, 0, 0} {
		message = binary.BigEndian.AppendUint16(message, field)
	}
	message = append(message, q.name...)
	message = binary.BigEndian.AppendUint16(message, typeA)
	return binary.BigEndian.AppendUint16(message, classIN)
}

// parseReply returns the address in the reply to a query. The error is errForeignReply
// when the message is not the reply. Any other error is final for this server.
func parseReply(message []byte, asked query) (netip.Addr, error) {
	r := &reader{message: message}
	header, err := r.bytes(headerSize)
	if err != nil || !r.repeats(asked, header) {
		return netip.Addr{}, errForeignReply
	}
	flags := binary.BigEndian.Uint16(header[2:])
	if flags&flagTruncated != 0 {
		return netip.Addr{}, errors.New("the reply is truncated")
	}
	if result := flags & maskResult; result != 0 {
		return netip.Addr{}, fmt.Errorf("the server reports the error code %d", result)
	}
	found, err := r.answers(binary.BigEndian.Uint16(header[6:]))
	if err != nil {
		return netip.Addr{}, fmt.Errorf("malformed reply: %w", err)
	}
	return found.address(asked.name)
}

// repeats reads the question section and reports whether header and question belong to
// the query.
func (r *reader) repeats(asked query, header []byte) bool {
	flags := binary.BigEndian.Uint16(header[2:])
	if binary.BigEndian.Uint16(header) != asked.id ||
		flags&(flagReply|maskOperation) != flagReply ||
		binary.BigEndian.Uint16(header[4:]) != 1 {
		return false
	}
	name, err := r.name()
	if err != nil || name != asked.name {
		return false
	}
	kind, err := r.bytes(4)
	return err == nil && binary.BigEndian.Uint32(kind) == typeA<<16|classIN
}

// answers holds the records of an answer section that can lead to an address.
type answers struct {
	aliases   map[string]string
	addresses map[string][]netip.Addr
}

// answers reads the complete section, so a malformed record behind a good one is an error.
// Each record takes at least 11 bytes, so the message limits the work.
func (r *reader) answers(count uint16) (answers, error) {
	found := answers{aliases: map[string]string{}, addresses: map[string][]netip.Addr{}}
	for range count {
		if err := r.answer(found); err != nil {
			return answers{}, err
		}
	}
	return found, nil
}

func (r *reader) answer(found answers) error {
	owner, err := r.name()
	if err != nil {
		return err
	}
	fields, err := r.bytes(10) // type, class, time to live, data length
	if err != nil {
		return err
	}
	dataStart := r.offset
	data, err := r.bytes(int(binary.BigEndian.Uint16(fields[8:])))
	if err != nil {
		return err
	}
	switch binary.BigEndian.Uint32(fields) {
	case typeA<<16 | classIN:
		address, ok := netip.AddrFromSlice(data)
		if !ok || !address.Is4() {
			return errors.New("an address has the wrong length")
		}
		found.addresses[owner] = append(found.addresses[owner], address)
	case typeCNAME<<16 | classIN:
		// The name can point back into the message, so read it there and not in data.
		target := reader{message: r.message, offset: dataStart}
		alias, err := target.name()
		if err != nil {
			return err
		}
		if target.offset != r.offset {
			return errors.New("an alias has the wrong length")
		}
		found.aliases[owner] = alias
	}
	return nil
}

// address follows the aliases of name to the first usable address. The order of the
// records has no meaning, because RFC 1034 does not define one. An alias counts once, so
// a loop ends.
func (a answers) address(name string) (netip.Addr, error) {
	for range len(a.aliases) + 1 {
		for _, address := range a.addresses[name] {
			if usable(address) {
				return address, nil
			}
		}
		if len(a.addresses[name]) > 0 {
			return netip.Addr{}, fmt.Errorf("the reply has only the local address %v", a.addresses[name][0])
		}
		name = a.aliases[name]
	}
	return netip.Addr{}, errors.New("the reply has no address for the name")
}

// usable refuses the addresses that reach this computer. The proxy listens there, so it
// would connect to itself. A DNS filter often returns them for a blocked name.
func usable(address netip.Addr) bool {
	return !address.IsLoopback() && !address.IsUnspecified()
}
