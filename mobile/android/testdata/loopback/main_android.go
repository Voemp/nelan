// Command loopback exercises the foreground service inside an offline,
// disposable Android emulator. It accepts no server or credential input.
// First import fixture.yaml using the system picker and connect.
package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/proxy"
)

var hold = flag.Duration("hold", 0, "keep successful application streams open for UI sampling (max 1m)")
var mixed = flag.Bool("mixed", false, "only use the loopback SOCKS entry, without the virtual address")

func guard() error {
	for _, check := range [][]string{{"getprop", "ro.kernel.qemu"}, {"settings", "get", "global", "airplane_mode_on"}} {
		b, err := exec.Command(check[0], check[1:]...).Output()
		if err != nil || strings.TrimSpace(string(b)) != "1" {
			return errors.New("only available on an emulator in airplane mode")
		}
	}
	b, err := exec.Command("dumpsys", "connectivity").Output()
	if err != nil || !bytes.Contains(b, []byte("VPN CONNECTED extra: VPN:top.voemp.nelan")) {
		return errors.New("connect the test profile in nelan first")
	}
	if *hold < 0 || *hold > time.Minute {
		return errors.New("invalid sampling duration")
	}
	return nil
}

func ask(proto string) (netip.Addr, error) {
	c, err := net.DialTimeout(proto, "198.18.0.2:53", 3*time.Second)
	if err != nil {
		return netip.Addr{}, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	m := dnsmessage.Message{Header: dnsmessage.Header{ID: 4711, RecursionDesired: true}, Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName("echo.test."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
	b, err := m.Pack()
	if err != nil {
		return netip.Addr{}, err
	}
	if proto == "tcp4" {
		b = append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...)
	}
	if _, err = c.Write(b); err != nil {
		return netip.Addr{}, err
	}
	buf := make([]byte, 4096)
	n := 0
	if proto == "tcp4" {
		if _, err = io.ReadFull(c, buf[:2]); err != nil {
			return netip.Addr{}, err
		}
		n = int(binary.BigEndian.Uint16(buf[:2]))
		if n > len(buf) {
			return netip.Addr{}, io.ErrShortBuffer
		}
		_, err = io.ReadFull(c, buf[:n])
	} else {
		n, err = c.Read(buf)
	}
	if err != nil {
		return netip.Addr{}, err
	}
	var response dnsmessage.Message
	if response.Unpack(buf[:n]) == nil && response.ID == m.ID && response.Response && len(response.Answers) == 1 {
		if a, ok := response.Answers[0].Body.(*dnsmessage.AResource); ok {
			ip := netip.AddrFrom4(a.A)
			if netip.MustParsePrefix("198.18.0.0/16").Contains(ip) && !netip.MustParsePrefix("198.18.0.0/30").Contains(ip) {
				return ip, nil
			}
		}
	}
	return netip.Addr{}, errors.New("did not receive the expected virtual A record")
}

func run() error {
	if err := guard(); err != nil {
		return err
	}
	ip := netip.MustParseAddr("127.0.0.1")
	if !*mixed {
		for _, proto := range []string{"udp4", "tcp4"} {
			addr, err := ask(proto)
			if err != nil {
				return fmt.Errorf("DNS over %s: %w", proto, err)
			}
			if !ip.IsLoopback() && ip != addr {
				return errors.New("virtual mapping changed")
			}
			ip = addr
			fmt.Printf("DNS %s echo.test -> %s\n", proto, ip)
		}
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(75 * time.Second))
		_, _ = io.Copy(c, c)
	}()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer pc.Close()
	go func() {
		b := make([]byte, 4096)
		for {
			n, from, err := pc.ReadFrom(b)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(b[:n], from)
		}
	}()
	d := &net.Dialer{Timeout: 4 * time.Second}
	dial := d.Dial
	if *mixed {
		p, err := proxy.SOCKS5("tcp4", "127.0.0.1:15691", nil, d)
		if err != nil {
			return err
		}
		dial = p.Dial
	}
	tcp, err := dial("tcp", netip.AddrPortFrom(ip, uint16(l.Addr().(*net.TCPAddr).Port)).String())
	if err != nil {
		return err
	}
	defer tcp.Close()
	streams := []net.Conn{tcp}
	if !*mixed {
		udp, err := d.Dial("udp4", netip.AddrPortFrom(ip, uint16(pc.LocalAddr().(*net.UDPAddr).Port)).String())
		if err != nil {
			return err
		}
		defer udp.Close()
		streams = append(streams, udp)
	}
	end := time.Now().Add(*hold)
	for seq := 1; ; seq++ {
		for i, c := range streams {
			payload := bytes.Repeat([]byte(fmt.Sprintf("nelan-%d-%d/", i, seq)), 80)
			_ = c.SetDeadline(time.Now().Add(4 * time.Second))
			if _, err := c.Write(payload); err != nil {
				return err
			}
			reply := make([]byte, len(payload))
			if _, err := io.ReadFull(c, reply); err != nil {
				return fmt.Errorf("%s echo: %w", c.LocalAddr().Network(), err)
			}
			if !bytes.Equal(reply, payload) {
				return errors.New("incorrect echo")
			}
			if seq == 1 {
				fmt.Printf("%s %d bytes round trip verified\n", c.LocalAddr().Network(), len(payload))
			}
		}
		if !time.Now().Before(end) {
			fmt.Println("verified rounds", seq)
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func main() {
	flag.Parse()
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
