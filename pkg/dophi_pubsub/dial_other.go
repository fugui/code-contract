//go:build !linux

package dophi_pubsub

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
)

const sockaddrUnixFullLen = 110

// BuildAbstractSockaddrUnix builds the 110B abstract sockaddr_un byte representation.
func BuildAbstractSockaddrUnix(uid uint32) [sockaddrUnixFullLen]byte {
	var sa [sockaddrUnixFullLen]byte
	binary.LittleEndian.PutUint16(sa[0:2], 1)
	sa[2] = 0
	name := fmt.Sprintf("broker_ns%d", uid)
	copy(sa[3:sockaddrUnixFullLen], name)
	return sa
}

// DialBrokerControl is only supported on Linux abstract sockets.
func DialBrokerControl(_ context.Context, _ uint32, _ string) (net.Conn, error) {
	return nil, errors.New("dophi_pubsub: abstract unix socket @broker_ns only supported on linux")
}
