//go:build linux

package proxy

import (
	"io"
	"net"
	"os"
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

func countPipes(g Gomega) int {
	fds, err := os.ReadDir("/proc/self/fd")
	g.Expect(err).NotTo(HaveOccurred())
	n := 0
	for _, fd := range fds {
		if target, err := os.Readlink("/proc/self/fd/" + fd.Name()); err == nil && strings.HasPrefix(target, "pipe:") {
			n++
		}
	}
	return n
}

// Splicing would pin a 1 MiB pipe per direction for every open connection.
func TestServeDoesNotHoldPipes(t *testing.T) {
	g := NewWithT(t)

	backend, err := net.Listen("tcp", "127.0.0.1:0")
	g.Expect(err).NotTo(HaveOccurred())
	defer backend.Close()
	go func() {
		for {
			c, err := backend.Accept()
			if err != nil {
				return
			}
			go copyConn(c, c)
		}
	}()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	g.Expect(err).NotTo(HaveOccurred())
	addr := backend.Addr().(*net.TCPAddr)
	tp := &tcpproxy{Listener: l, Endpoints: []*net.SRV{{Target: addr.IP.String(), Port: uint16(addr.Port)}}}
	defer l.Close()
	go tp.Run()

	before := countPipes(g)

	conn, err := net.Dial("tcp", l.Addr().String())
	g.Expect(err).NotTo(HaveOccurred())
	defer conn.Close()
	_, err = conn.Write([]byte("ping"))
	g.Expect(err).NotTo(HaveOccurred())
	buf := make([]byte, 4)
	_, err = io.ReadFull(conn, buf)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(string(buf)).To(Equal("ping"))

	g.Expect(countPipes(g)).To(Equal(before))
}
