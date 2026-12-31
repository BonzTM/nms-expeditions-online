package main

import (
	"debug/elf"
	"fmt"
)

// checkELF accepts only a file for x86-64 that needs no loader and no library.
func checkELF(path string) (err error) {
	file, err := elf.Open(path)
	if err != nil {
		return fmt.Errorf("read the ELF file: %w", err)
	}
	defer closeFile(file, &err)
	if file.Class != elf.ELFCLASS64 || file.Machine != elf.EM_X86_64 {
		return fmt.Errorf("the file is for %v, %v", file.Machine, file.Class)
	}
	for _, segment := range file.Progs {
		if segment.Type == elf.PT_INTERP {
			return errDynamic
		}
	}
	libraries, err := file.ImportedLibraries()
	if err != nil {
		return fmt.Errorf("read the libraries: %w", err)
	}
	if len(libraries) > 0 {
		return fmt.Errorf("the file needs the libraries %q", libraries)
	}
	return nil
}
