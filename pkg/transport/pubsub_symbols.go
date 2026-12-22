package transport

import (
	"debug/elf"
	"fmt"
)

const (
	// DefaultPubsubLibraryName is the shared library exporting PUBSUB_ProduceDataOneWay & pubsubSubscribePassiveProc.
	DefaultPubsubLibraryName = "libdophipubsub.so"
	// PubsubProduceOneWaySymbol is the ADR-42 D1 primary publish-side uprobe symbol (P-1).
	PubsubProduceOneWaySymbol = "PUBSUB_ProduceDataOneWay"
	// PubsubSubscribePassiveSymbol is the ADR-46 D1 passive subscribe-side convergence uprobe symbol (P-2).
	PubsubSubscribePassiveSymbol = "pubsubSubscribePassiveProc"
)

// FindPubsubLibraryPath scans /proc/<pid>/maps for the mapped executable libdophipubsub.so path.
func FindPubsubLibraryPath(procRoot string, pid uint32) (string, error) {
	return FindMappedLibraryPath(procRoot, pid, DefaultPubsubLibraryName)
}

// ResolvePubsubSymbolOffset resolves the ELF file offset of PUBSUB_ProduceDataOneWay using pure Go debug/elf.
func ResolvePubsubSymbolOffset(soPath string) (uint64, error) {
	return ResolveSymbolFileOffset(soPath, PubsubProduceOneWaySymbol)
}

// ResolvePubsubSubscribePassiveOffset resolves the ELF file offset of pubsubSubscribePassiveProc using pure Go debug/elf.
func ResolvePubsubSubscribePassiveOffset(soPath string) (uint64, error) {
	return ResolveSymbolFileOffset(soPath, PubsubSubscribePassiveSymbol)
}

// ResolveSymbolFileOffset resolves any STT_FUNC / defined ELF symbol's file offset from .dynsym or .symtab.
func ResolveSymbolFileOffset(soPath, symbolName string) (uint64, error) {
	f, err := elf.Open(soPath)
	if err != nil {
		return 0, fmt.Errorf("open elf %s failed: %w", soPath, err)
	}
	defer f.Close()

	dynSyms, dynErr := f.DynamicSymbols()
	staticSyms, staticErr := f.Symbols()
	if (dynErr != nil || len(dynSyms) == 0) && (staticErr != nil || len(staticSyms) == 0) {
		return 0, fmt.Errorf("%w: dynamic and static symbol tables are empty in %s", ErrSymbolNotFound, soPath)
	}

	var matched *elf.Symbol
	scan := func(list []elf.Symbol) {
		for i := range list {
			s := list[i]
			if s.Name != symbolName || s.Value == 0 || s.Section == elf.SHN_UNDEF {
				continue
			}
			if matched == nil || (elf.ST_TYPE(s.Info) == elf.STT_FUNC && elf.ST_TYPE(matched.Info) != elf.STT_FUNC) {
				symCopy := s
				matched = &symCopy
			}
		}
	}
	scan(staticSyms)
	scan(dynSyms)

	if matched == nil || matched.Value == 0 {
		return 0, fmt.Errorf("%w: %s in %s", ErrSymbolNotFound, symbolName, soPath)
	}

	for _, prog := range f.Progs {
		if prog.Type == elf.PT_LOAD && (prog.Flags&elf.PF_X) != 0 {
			if matched.Value >= prog.Vaddr && matched.Value < prog.Vaddr+prog.Filesz {
				return matched.Value - prog.Vaddr + prog.Off, nil
			}
		}
	}
	for _, prog := range f.Progs {
		if prog.Type == elf.PT_LOAD {
			if matched.Value >= prog.Vaddr && matched.Value < prog.Vaddr+prog.Filesz {
				return matched.Value - prog.Vaddr + prog.Off, nil
			}
		}
	}
	return matched.Value, nil
}
