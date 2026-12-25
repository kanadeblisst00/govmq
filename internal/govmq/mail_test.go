package govmq

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"
)

func testCertificate(t *testing.T) (tls.Certificate, *x509.CertPool) {
	return testCertificateIPs(t, []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")})
}
func testCertificateIPs(t *testing.T, ips []net.IP) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"localhost"}, IPAddresses: ips, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cp := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	kp := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	pair, err := tls.X509KeyPair(cp, kp)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(cp)
	return pair, pool
}

type smtpCapture struct {
	User, Password, Message string
	From                    string
	Auth                    string
	Recipients              int
	TLS                     bool
}

func smtpFixture(t *testing.T, host, mode, failure string, cert tls.Certificate) (string, <-chan smtpCapture) {
	t.Helper()
	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	result := make(chan smtpCapture, 1)
	go func() {
		var captured smtpCapture
		defer func() { result <- captured }()
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(12 * time.Second))
		if mode == "ssl" {
			tc := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
			if tc.Handshake() != nil {
				return
			}
			conn = tc
			captured.TLS = true
		}
		reader := bufio.NewReader(conn)
		reply := func(s string) bool { _, err := fmt.Fprint(conn, s+"\r\n"); return err == nil }
		read := func() (string, error) { s, err := reader.ReadString('\n'); return strings.TrimRight(s, "\r\n"), err }
		if !reply("220 localhost SMTP") {
			return
		}
		for {
			line, err := read()
			if err != nil {
				return
			}
			switch {
			case strings.HasPrefix(line, "EHLO "):
				reply("250-localhost")
				if !captured.TLS && failure != "no-starttls" {
					reply("250-STARTTLS")
				}
				if failure == "cram" {
					reply("250 AUTH CRAM-MD5")
				} else if failure == "plain" {
					reply("250 AUTH PLAIN")
				} else {
					reply("250 AUTH LOGIN PLAIN")
				}
			case line == "STARTTLS":
				reply("220 ready for TLS")
				tc := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
				if tc.Handshake() != nil {
					return
				}
				conn = tc
				reader = bufio.NewReader(conn)
				captured.TLS = true
			case line == "AUTH LOGIN":
				captured.Auth = "LOGIN"
				if !captured.TLS {
					return
				}
				if failure == "auth" {
					reply("535 authentication rejected")
					continue
				}
				reply("334 VXNlcm5hbWU6")
				user, err := read()
				if err != nil {
					return
				}
				b, _ := base64.StdEncoding.DecodeString(user)
				captured.User = string(b)
				reply("334 UGFzc3dvcmQ6")
				password, err := read()
				if err != nil {
					return
				}
				b, _ = base64.StdEncoding.DecodeString(password)
				captured.Password = string(b)
				reply("235 authenticated")
			case line == "AUTH CRAM-MD5":
				captured.Auth = "CRAM-MD5"
				challenge := "<fixture@example.test>"
				reply("334 " + base64.StdEncoding.EncodeToString([]byte(challenge)))
				response, err := read()
				if err != nil {
					return
				}
				decoded, _ := base64.StdEncoding.DecodeString(response)
				parts := strings.SplitN(string(decoded), " ", 2)
				mac := hmac.New(md5.New, []byte(" secret with spaces "))
				mac.Write([]byte(challenge))
				if len(parts) != 2 || parts[1] != fmt.Sprintf("%x", mac.Sum(nil)) {
					reply("535 invalid digest")
					continue
				}
				captured.User = parts[0]
				captured.Password = " secret with spaces "
				reply("235 authenticated")
			case strings.HasPrefix(line, "AUTH PLAIN"):
				captured.Auth = "PLAIN"
				encoded := strings.TrimPrefix(line, "AUTH PLAIN")
				if encoded == "" {
					reply("334 ")
					encoded, err = read()
					if err != nil {
						return
					}
				}
				decoded, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
				parts := strings.Split(string(decoded), "\x00")
				if len(parts) != 3 {
					reply("535 invalid plain")
					continue
				}
				captured.User = parts[1]
				captured.Password = parts[2]
				reply("235 authenticated")
			case strings.HasPrefix(line, "MAIL FROM:"):
				captured.From = line
				reply("250 sender accepted")
			case strings.HasPrefix(line, "RCPT TO:"):
				if failure == "recipient" || failure == "partial" && strings.Contains(line, "rejected@") {
					reply("550 recipient rejected")
				} else {
					captured.Recipients++
					reply("250 recipient accepted")
				}
			case line == "DATA":
				reply("354 send message")
				var b strings.Builder
				for {
					line, err = read()
					if err != nil {
						return
					}
					if line == "." {
						break
					}
					b.WriteString(line + "\r\n")
				}
				captured.Message = b.String()
				reply("250 queued")
			case line == "QUIT":
				if failure == "quit" {
					reply("451 disconnect error")
				} else {
					reply("221 bye")
				}
				return
			case line == "RSET":
				reply("250 reset")
			default:
				reply("500 unsupported")
			}
		}
	}()
	return port, result
}

func TestSMTPLegacyAuthenticationAndRecipients(t *testing.T) {
	cert, roots := testCertificate(t)
	for _, behavior := range []string{"cram", "plain", "partial", "quit", "duplicates"} {
		t.Run(behavior, func(t *testing.T) {
			port, result := smtpFixture(t, "127.0.0.1", "ssl", behavior, cert)
			c := mailConfig{Host: "127.0.0.1", Port: port, User: "sender@example.test", Password: " secret with spaces ", From: "sender@example.test", Name: "System", Encryption: "ssl"}
			to := []string{"first@example.test", "second@example.test"}
			if behavior == "partial" {
				to = []string{"rejected@example.test", "second@example.test"}
			}
			if behavior == "duplicates" {
				to = append(to, "FIRST@example.test")
			}
			err := deliverMail(context.Background(), c, to, "test", "body", &tls.Config{RootCAs: roots})
			if (err != nil) != (behavior == "partial") {
				t.Fatal("delivery result", err)
			}
			captured := <-result
			expected := 2
			if behavior == "partial" {
				expected = 1
			}
			if captured.Recipients != expected || captured.Message == "" {
				t.Fatal("accepted recipients did not receive message", captured)
			}
			if captured.User != c.User || captured.Password != c.Password {
				t.Fatal("authentication changed", captured.Auth)
			}
		})
	}
}
func TestSMTPProtocols(t *testing.T) {
	cert, roots := testCertificate(t)
	for _, host := range []string{"127.0.0.1", "::1"} {
		for _, mode := range []string{"ssl", "tls"} {
			t.Run(host+"/"+mode, func(t *testing.T) {
				port, result := smtpFixture(t, host, mode, "", cert)
				c := mailConfig{Host: host, Port: port, User: "sender@example.test", Password: " secret with spaces ", From: "sender@example.test", Name: "系统通知", Encryption: mode}
				err := deliverMail(context.Background(), c, []string{"one@example.test", "two@example.test"}, "补单通知", "<p>中文正文 &amp; test</p>", &tls.Config{RootCAs: roots})
				if err != nil {
					t.Fatal(err)
				}
				captured := <-result
				if !captured.TLS || captured.User != c.User || captured.Password != c.Password || captured.Recipients != 2 {
					t.Fatalf("SMTP exchange wrong: %+v", captured)
				}
				_, encoded, _ := strings.Cut(captured.Message, "\r\n\r\n")
				b, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(encoded), ""))
				if err != nil || string(b) != "<p>中文正文 &amp; test</p>" {
					t.Fatal("SMTP UTF-8 body changed", err)
				}
			})
		}
	}
	for _, mode := range []string{"ssl", "tls"} {
		for _, failure := range []string{"untrusted", "wrong-name", "auth", "recipient", "no-starttls"} {
			if mode == "ssl" && failure == "no-starttls" {
				continue
			}
			t.Run(mode+"/"+failure, func(t *testing.T) {
				pair := cert
				trusted := roots
				if failure == "wrong-name" {
					bad, badRoots := testCertificateIPs(t, []net.IP{net.ParseIP("127.0.0.2")})
					pair = bad
					trusted = badRoots
				}
				port, result := smtpFixture(t, "127.0.0.1", mode, failure, pair)
				cfg := &tls.Config{RootCAs: trusted}
				if failure == "untrusted" {
					cfg = &tls.Config{RootCAs: x509.NewCertPool()}
				}
				c := mailConfig{Host: "127.0.0.1", Port: port, User: "sender@example.test", Password: "must-not-leak", From: "sender@example.test", Encryption: mode}
				err := deliverMail(context.Background(), c, []string{"recipient@example.test"}, "test", "body", cfg)
				if err == nil {
					t.Fatal("SMTP failure accepted")
				}
				captured := <-result
				if (failure == "untrusted" || failure == "wrong-name" || failure == "no-starttls") && (captured.User != "" || captured.Password != "" || captured.Message != "") {
					t.Fatal("credentials sent before TLS verification")
				}
			})
		}
	}
}
