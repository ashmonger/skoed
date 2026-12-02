// Acceptance test for the configuration the package installs as
// /etc/skoed/config.yaml (packaging/config.example.yaml).
//
//	FS-PackagingDebInstallsCleanly → TestDefaultConfigStartsAndAnswers
//
// The scenario says the installed package reports active (running) once
// enabled, which it can only do with the configuration it ships. The
// package itself is installed and started on a Debian 13 container
// outside this suite; this test pins the part of it that depends on the
// shipped file.
//
// The shipped file enables both address families on port 53, and the
// daemon exited at start on Debian 13 with:
//
//	listen tcp 0.0.0.0:53: bind: address already in use
//
// The test starts a node from the shipped file with only the data dir,
// the API, Raft and DNS ports moved, as several nodes run on one host
// here. The DNS listen section keeps its address-family flags and its
// wildcard addresses, which are what made the start fail; the port
// number takes no part in that failure.

package acceptance

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/miekg/dns"
	"gopkg.in/yaml.v3"
)

const shippedConfig = "../../packaging/config.example.yaml"

// writeShippedConfig copies the shipped config to dir/config.yaml with
// the data dir and the ports replaced.
func writeShippedConfig(t *testing.T, dir string, dnsPort, apiPort, raftPort int) {
	t.Helper()
	data, err := os.ReadFile(shippedConfig)
	if err != nil {
		t.Fatalf("read shipped config: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse shipped config: %v", err)
	}
	node, ok := doc["node"].(map[string]any)
	if !ok {
		t.Fatalf("shipped config has no node section")
	}
	dnsSection, _ := node["dns"].(map[string]any)
	listen, ok := dnsSection["listen"].(map[string]any)
	if !ok {
		t.Fatalf("shipped config has no node.dns.listen section")
	}
	t.Logf("shipped node.dns.listen: %v", listen)

	node["data_dir"] = dir
	node["api_address"] = fmt.Sprintf("127.0.0.1:%d", apiPort)
	node["raft_address"] = fmt.Sprintf("127.0.0.1:%d", raftPort)
	listen["port"] = dnsPort

	out, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), out, 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

func TestDefaultConfigStartsAndAnswers(t *testing.T) {
	t.Parallel()

	bin := skoedBinary(t)
	if _, err := os.Stat(bin); os.IsNotExist(err) {
		t.Skipf("skoed binary not found at %s (set SKOED_BINARY to override)", bin)
	}

	dir := t.TempDir()
	dnsPort, apiPort, raftPort := freeUDPPort(t), freeTCPPort(t), freeRaftPort(t)
	writeShippedConfig(t, dir, dnsPort, apiPort, raftPort)

	cmd := exec.Command(bin, "--config", filepath.Join(dir, "config.yaml"))
	cmd.Dir = dir
	output := captureOutput(cmd)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	exited, err := startReaped(cmd)
	if err != nil {
		t.Fatalf("start skoed: %v", err)
	}
	t.Cleanup(func() { killAndReap(cmd, exited) })

	n := &Node{
		DNSAddr: fmt.Sprintf("127.0.0.1:%d", dnsPort),
		APIBase: fmt.Sprintf("http://127.0.0.1:%d", apiPort),
		cmd:     cmd,
		exited:  exited,
		output:  output,
		ports:   []int{dnsPort, apiPort, raftPort, raftPort + 1},
	}
	waitReady(t, n)
	setupAuth(t, n)

	// A local record is answered without any upstream, so the test does
	// not depend on the host reaching the default public resolvers.
	addLocalA(t, n, "default-config.test", "192.0.2.53")

	servers := []string{n.DNSAddr}
	if c, err := net.ListenPacket("udp6", "[::1]:0"); err == nil {
		c.Close()
		servers = append(servers, fmt.Sprintf("[::1]:%d", dnsPort))
	} else {
		t.Logf("IPv6 loopback not available, querying over IPv4 only: %v", err)
	}
	for _, server := range servers {
		r := dnsQuery(t, server, "default-config.test", dns.TypeA)
		assertRcode(t, r, dns.RcodeSuccess)
		assertAnswerA(t, r, "192.0.2.53")
	}
}
