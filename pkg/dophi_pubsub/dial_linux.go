//go:build linux

package dophi_pubsub

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

const sockaddrUnixFullLen = 110

// BuildAbstractSockaddrUnix builds the exact 110B zero-padded abstract sockaddr_un for @broker_ns<uid>.
func BuildAbstractSockaddrUnix(uid uint32) [sockaddrUnixFullLen]byte {
	var sa [sockaddrUnixFullLen]byte
	binary.LittleEndian.PutUint16(sa[0:2], syscall.AF_UNIX)
	sa[2] = 0 // abstract namespace leading NUL
	name := fmt.Sprintf("broker_ns%d", uid)
	copy(sa[3:sockaddrUnixFullLen], name)
	return sa
}

// DialBrokerControl connects to @broker_ns<uid> using exact 110B sockaddr_un length.
// Same-netns requires zero extra Linux capabilities. Cross-netns locks the OS thread via runtime.LockOSThread().
func DialBrokerControl(ctx context.Context, uid uint32, netnsPath string) (net.Conn, error) {
	if netnsPath != "" && !sameNetNS("/proc/self/ns/net", netnsPath) {
		return dialBrokerCrossNetNS(ctx, uid, netnsPath)
	}
	return dialBrokerDirect(ctx, uid)
}

func dialBrokerDirect(_ context.Context, uid uint32) (net.Conn, error) {
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("dophi_pubsub: socket(AF_UNIX) failed: %w", err)
	}
	sa := BuildAbstractSockaddrUnix(uid)
	_, _, errno := syscall.Syscall(
		syscall.SYS_CONNECT,
		uintptr(fd),
		uintptr(unsafe.Pointer(&sa[0])),
		uintptr(sockaddrUnixFullLen),
	)
	if errno != 0 {
		_ = syscall.Close(fd)
		return nil, fmt.Errorf("dophi_pubsub: connect(@broker_ns%d) failed: %w", uid, errno)
	}
	f := os.NewFile(uintptr(fd), fmt.Sprintf("broker_ns%d", uid))
	if f == nil {
		_ = syscall.Close(fd)
		return nil, fmt.Errorf("dophi_pubsub: os.NewFile failed")
	}
	conn, err := net.FileConn(f)
	_ = f.Close()
	if err != nil {
		return nil, fmt.Errorf("dophi_pubsub: net.FileConn failed: %w", err)
	}
	return conn, nil
}

func dialBrokerCrossNetNS(ctx context.Context, uid uint32, targetNetnsPath string) (net.Conn, error) {
	runtime.LockOSThread()
	origFD, err := syscall.Open("/proc/self/ns/net", syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("dophi_pubsub: open self netns failed: %w", err)
	}
	defer func() { _ = syscall.Close(origFD) }()

	targetFD, err := syscall.Open(targetNetnsPath, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("dophi_pubsub: open target netns %s failed: %w", targetNetnsPath, err)
	}
	defer func() { _ = syscall.Close(targetFD) }()

	if _, _, errno := syscall.Syscall(sysSetNS, uintptr(targetFD), uintptr(syscall.CLONE_NEWNET), 0); errno != 0 {
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("dophi_pubsub: setns(target) failed: %w", errno)
	}

	conn, dialErr := dialBrokerDirect(ctx, uid)

	// 必须恢复原始 netns 后才可 UnlockOSThread；若恢复失败则故意保持锁定让 Go 调度器丢弃该 OS 线程，防止污染其余 goroutine
	if _, _, errno := syscall.Syscall(sysSetNS, uintptr(origFD), uintptr(syscall.CLONE_NEWNET), 0); errno != 0 {
		if conn != nil {
			_ = conn.Close()
		}
		return nil, fmt.Errorf("dophi_pubsub: critical restore netns failed (thread tainted): %w", errno)
	}
	runtime.UnlockOSThread()
	return conn, dialErr
}

func sameNetNS(a, b string) bool {
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return false
	}
	return os.SameFile(sa, sb)
}
