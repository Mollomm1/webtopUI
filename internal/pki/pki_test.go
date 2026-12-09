package pki

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"
	"time"
)

func TestIssueAndVerify(t *testing.T) {
	ca, keyPEM, err := NewCA("test")
	if err != nil {
		t.Fatal(err)
	}
	again, err := LoadCA(ca.PEM, keyPEM)
	if err != nil || again.Fingerprint() != ca.Fingerprint() {
		t.Fatalf("reload: %v", err)
	}

	// Agent enrollment: key + CSR, signed by the CA.
	agentKey, csr, err := NewKeyAndCSR("ignored")
	if err != nil {
		t.Fatal(err)
	}
	iss, err := ca.SignCSR(csr, RoleAgent, "agent-123", AgentLifetime)
	if err != nil {
		t.Fatal(err)
	}
	agentCert, err := tls.X509KeyPair(iss.PEM, agentKey)
	if err != nil {
		t.Fatal(err)
	}
	id, err := Verify(agentCert.Certificate, ca.Pool(), RoleAgent)
	if err != nil || id.Name != "agent-123" || id.Serial != iss.Serial {
		t.Fatalf("verify agent: %+v %v", id, err)
	}
	// An agent certificate is not a manager certificate.
	if _, err := Verify(agentCert.Certificate, ca.Pool(), RoleManager); err == nil {
		t.Fatal("agent cert accepted as manager")
	}

	srv, err := ca.ServerCertificate("replica-1", []string{"manager.example"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(srv.Certificate, ca.Pool(), RoleManager); err != nil {
		t.Fatalf("verify manager: %v", err)
	}
	if _, err := VerifyPinned(srv.Certificate, ca.Fingerprint()); err != nil {
		t.Fatalf("pinned: %v", err)
	}

	// Another installation's CA is refused both ways.
	other, _, _ := NewCA("other")
	if _, err := VerifyPinned(srv.Certificate, other.Fingerprint()); err == nil {
		t.Fatal("pinned to the wrong CA")
	}
	if _, err := Verify(agentCert.Certificate, other.Pool(), RoleAgent); err == nil {
		t.Fatal("foreign CA accepted")
	}
	rogue, _ := other.ServerCertificate("rogue", nil, nil)
	if _, err := VerifyPinned(append(rogue.Certificate, ca.Cert.Raw), ca.Fingerprint()); err == nil {
		t.Fatal("a chain naming our CA but signed by another was accepted")
	}

	// Renewal with the same key.
	csr2, err := CSRFor(agentKey, "agent-123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ca.SignCSR(csr2, RoleAgent, "agent-123", time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := ca.SignCSR([]byte("junk"), RoleAgent, "x", time.Hour); err == nil {
		t.Fatal("junk CSR signed")
	}
	_ = x509.NewCertPool()
}

func TestJoinToken(t *testing.T) {
	fp := strings.Repeat("ab", 32)
	tok := JoinToken{ID: "abcdEFGH12", Secret: "s3cr3t-s3cr3t_s3cr3t", CAFingerprint: fp}
	got, err := ParseJoinToken(" " + tok.String() + "\n")
	if err != nil || got != tok {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	for _, bad := range []string{"", "wtj1.a.b.c", "wtj2.abcdEFGH12.s3cr3t-s3cr3t_s3cr3t." + fp,
		"wtj1.abcdEFGH12.short." + fp, "wtj1.abcdEFGH12.s3cr3t-s3cr3t_s3cr3t.zz",
		"wtj1.abc$EFGH12.s3cr3t-s3cr3t_s3cr3t." + fp} {
		if _, err := ParseJoinToken(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if string(HashSecret("a")) == string(HashSecret("b")) {
		t.Fatal("hash collision")
	}
}

func TestCheckCSR(t *testing.T) {
	_, csr, err := NewKeyAndCSR("agent")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CheckCSR(csr); err != nil {
		t.Fatalf("valid request refused: %v", err)
	}
	// A request whose signature does not match (one byte of the body flipped).
	b, _ := pem.Decode(csr)
	b.Bytes[len(b.Bytes)/2] ^= 0xff
	for name, in := range map[string][]byte{
		"junk":      []byte("junk"),
		"tampered":  pem.EncodeToMemory(b),
		"not a CSR": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte{1, 2, 3}}),
	} {
		if _, err := CheckCSR(in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
