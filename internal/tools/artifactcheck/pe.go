package main

import (
	"debug/pe"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

var (
	errDynamic     = errors.New("the file has a program interpreter, so it is not static")
	errNoManifest  = errors.New("the file has no manifest; is the .syso in cmd/nms-expeditions-online?")
	errBadResource = errors.New("the resources are malformed")
)

const (
	manifestType = 24 // RT_MANIFEST
	// subdirectory marks an entry of the resource tree that points to another table.
	subdirectory = 1 << 31
)

// windowsDLLs returns the DLLs that a build without cgo imports. Go loads the others
// at run time from the system folder. Add a name only for a DLL that Windows contains.
func windowsDLLs() []string { return []string{"kernel32.dll"} }

// checkPE accepts only a console program for x86-64 that imports nothing but DLLs of
// Windows and asks for administrator rights.
func checkPE(path string) (err error) {
	file, err := pe.Open(path)
	if err != nil {
		return fmt.Errorf("read the PE file: %w", err)
	}
	defer closeFile(file, &err)
	header, ok := file.OptionalHeader.(*pe.OptionalHeader64)
	if !ok || file.Machine != pe.IMAGE_FILE_MACHINE_AMD64 {
		return fmt.Errorf("the file is for machine %#x", file.Machine)
	}
	if header.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_CUI {
		return fmt.Errorf("the file has subsystem %d and no console", header.Subsystem)
	}
	if err = checkImports(file); err != nil {
		return err
	}
	manifest, err := findManifest(file, header)
	if err != nil {
		return err
	}
	return checkManifest(manifest)
}

func checkImports(file *pe.File) error {
	// ImportedLibraries always returns nil, so the names come from the symbols.
	symbols, err := file.ImportedSymbols()
	if err != nil {
		return fmt.Errorf("read the imports: %w", err)
	}
	if len(symbols) == 0 {
		return errors.New("the file has no imports, so the check read nothing")
	}
	for _, symbol := range symbols {
		_, dll, _ := strings.Cut(symbol, ":")
		if !slices.Contains(windowsDLLs(), strings.ToLower(dll)) {
			return fmt.Errorf("the file imports %s, which is not on the list of Windows DLLs", dll)
		}
	}
	return nil
}

func checkManifest(manifest []byte) error {
	var document struct {
		Level struct {
			Value string `xml:"level,attr"`
		} `xml:"trustInfo>security>requestedPrivileges>requestedExecutionLevel"`
	}
	if err := xml.Unmarshal(manifest, &document); err != nil { //nolint:gosec // the caller built the file, and the result is one string
		return fmt.Errorf("parse the manifest: %w", err)
	}
	if document.Level.Value != "requireAdministrator" {
		return fmt.Errorf("the manifest asks for %q, not for requireAdministrator", document.Level.Value)
	}
	return nil
}

// findManifest walks the three levels of the resource tree: type, name, language.
func findManifest(file *pe.File, header *pe.OptionalHeader64) ([]byte, error) {
	start := header.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_RESOURCE].VirtualAddress
	if start == 0 {
		return nil, errNoManifest
	}
	tree, err := readAt(file, start)
	if err != nil {
		return nil, err
	}
	names, ok, err := lookup(tree, subdirectory, func(id uint32) bool { return id == manifestType })
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errNoManifest
	}
	first := func(uint32) bool { return true }
	languages, _, err := lookup(tree, names, first)
	if err != nil {
		return nil, err
	}
	leaf, _, err := lookup(tree, languages, first)
	if err != nil {
		return nil, err
	}
	if leaf&subdirectory != 0 || uint64(leaf)+8 > uint64(len(tree)) {
		return nil, errBadResource
	}
	data, err := readAt(file, binary.LittleEndian.Uint32(tree[leaf:]))
	if err != nil {
		return nil, err
	}
	size := binary.LittleEndian.Uint32(tree[leaf+4:])
	if uint64(size) > uint64(len(data)) {
		return nil, errBadResource
	}
	return data[:size], nil
}

// lookup returns the target of the first entry with a matching ID in one table.
func lookup(tree []byte, table uint32, match func(id uint32) bool) (target uint32, ok bool, err error) {
	const headerSize, entrySize = 16, 8
	offset := uint64(table &^ subdirectory)
	if table&subdirectory == 0 || offset+headerSize > uint64(len(tree)) {
		return 0, false, errBadResource
	}
	named := binary.LittleEndian.Uint16(tree[offset+12:])
	numbered := binary.LittleEndian.Uint16(tree[offset+14:])
	entries := tree[offset+headerSize:]
	count := int(named) + int(numbered)
	if count*entrySize > len(entries) {
		return 0, false, errBadResource
	}
	for entry := range slices.Chunk(entries[:count*entrySize], entrySize) {
		if match(binary.LittleEndian.Uint32(entry)) {
			return binary.LittleEndian.Uint32(entry[4:]), true, nil
		}
	}
	return 0, false, nil
}

// readAt returns the bytes from a virtual address to the end of its section.
func readAt(file *pe.File, address uint32) ([]byte, error) {
	for _, section := range file.Sections {
		if address < section.VirtualAddress || address-section.VirtualAddress >= section.Size {
			continue
		}
		data, err := section.Data()
		if err != nil {
			return nil, fmt.Errorf("read section %s: %w", section.Name, err)
		}
		if offset := address - section.VirtualAddress; uint64(offset) < uint64(len(data)) {
			return data[offset:], nil
		}
	}
	return nil, errBadResource
}

// closeFile reports a failed close when nothing else failed.
func closeFile(file io.Closer, err *error) {
	if closeErr := file.Close(); closeErr != nil && *err == nil {
		*err = fmt.Errorf("close the file: %w", closeErr)
	}
}
