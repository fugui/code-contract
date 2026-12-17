package transport_test

import (
	"debug/elf"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"code-contract/pkg/transport"
)

func TestFindPubsubLibraryPath_AndMissingLibrary(t *testing.T) {
	tempDir := t.TempDir()
	pid := uint32(77177)
	mapsDir := filepath.Join(tempDir, fmt.Sprintf("%d", pid))
	if err := os.MkdirAll(mapsDir, 0755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	mapsContent := "7f1000000000-7f1000050000 r-xp 00000000 08:01 1001 /opt/dophi/lib/libdophipubsub.so\n"
	if err := os.WriteFile(filepath.Join(mapsDir, "maps"), []byte(mapsContent), 0644); err != nil {
		t.Fatalf("write maps failed: %v", err)
	}

	path, err := transport.FindPubsubLibraryPath(tempDir, pid)
	if err != nil {
		t.Fatalf("FindPubsubLibraryPath failed: %v", err)
	}
	if path != "/opt/dophi/lib/libdophipubsub.so" {
		t.Fatalf("path = %q, want /opt/dophi/lib/libdophipubsub.so", path)
	}

	// 缺失 libdophipubsub.so 返回 ErrLibraryNotFound
	_ = os.WriteFile(filepath.Join(mapsDir, "maps"), []byte("7f1000000000-7f1000050000 r-xp 00000000 08:01 1001 /lib/libc.so.6\n"), 0644)
	if _, err := transport.FindPubsubLibraryPath(tempDir, pid); !errors.Is(err, transport.ErrLibraryNotFound) {
		t.Fatalf("expected ErrLibraryNotFound, got %v", err)
	}
}

func TestResolvePubsubSymbolOffset_DynamicELFFixture(t *testing.T) {
	clang, err := exec.LookPath("clang")
	if err != nil {
		t.Skip("clang not available")
	}

	tempDir := t.TempDir()
	cSource := filepath.Join(tempDir, "pubsub_fixture.c")
	soPath := filepath.Join(tempDir, "libdophipubsub.so")
	cCode := `
__attribute__((visibility("default"))) int PUBSUB_ProduceDataOneWay(void* hTopicHandle, const void* pcMsgBuf, unsigned int uiBufLength, void* pstAttr) {
    return 0;
}
`
	if err := os.WriteFile(cSource, []byte(cCode), 0644); err != nil {
		t.Fatalf("write c source failed: %v", err)
	}
	if out, err := exec.Command(clang, "-shared", "-fPIC", "-O2", "-o", soPath, cSource).CombinedOutput(); err != nil {
		t.Fatalf("clang build shared library failed: %v, out: %s", err, string(out))
	}
	if strip, sErr := exec.LookPath("llvm-strip"); sErr == nil {
		_ = exec.Command(strip, "--strip-all", soPath).Run()
	}

	offset, err := transport.ResolvePubsubSymbolOffset(soPath)
	if err != nil {
		t.Fatalf("ResolvePubsubSymbolOffset failed: %v", err)
	}
	if offset == 0 {
		t.Fatalf("expected non-zero PUBSUB_ProduceDataOneWay file offset")
	}

	ef, err := elf.Open(soPath)
	if err != nil {
		t.Fatalf("elf.Open failed: %v", err)
	}
	defer ef.Close()
	inExec := false
	for _, prog := range ef.Progs {
		if prog.Type == elf.PT_LOAD && (prog.Flags&elf.PF_X) != 0 && offset >= prog.Off && offset < prog.Off+prog.Filesz {
			inExec = true
			break
		}
	}
	if !inExec {
		t.Fatalf("offset 0x%x not in executable PT_LOAD segment", offset)
	}

	// 缺失符号的共享库返回 ErrSymbolNotFound
	cNoSym := filepath.Join(tempDir, "nosym.c")
	soNoSym := filepath.Join(tempDir, "libnosym.so")
	_ = os.WriteFile(cNoSym, []byte("int other_func(void) { return 1; }\n"), 0644)
	if out, err := exec.Command(clang, "-shared", "-fPIC", "-o", soNoSym, cNoSym).CombinedOutput(); err != nil {
		t.Fatalf("build nosym failed: %v, out: %s", err, string(out))
	}
	if _, err := transport.ResolvePubsubSymbolOffset(soNoSym); !errors.Is(err, transport.ErrSymbolNotFound) {
		t.Fatalf("expected ErrSymbolNotFound, got %v", err)
	}
}
