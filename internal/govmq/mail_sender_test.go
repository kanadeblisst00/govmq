package govmq

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/mail"
	"os"
	"strconv"
	"strings"
	"testing"
)

// Locked PHPMailer 6.12.0 preSend provides the normalized sender and unchanged
// credentials. The PHP probe prepares messages offline without any SMTP socket.
func TestPHPSMTPStoredSenderDelivery(t *testing.T) {
	raw, err := os.ReadFile("testdata/php-smtp-senders.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct{ Raw, From, User, Password string }
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	cert, roots := testCertificate(t)
	for i, fixture := range fixtures {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			port, result := smtpFixture(t, "127.0.0.1", "ssl", "", cert)
			c := mailConfig{Host: "127.0.0.1", Port: port, User: fixture.User, Password: fixture.Password, From: fixture.Raw, Name: "系统", Encryption: "ssl"}
			if err := deliverMail(context.Background(), c, []string{"receiver@example.test"}, "notify", "<p>synthetic</p>", &tls.Config{RootCAs: roots}); err != nil {
				t.Fatal(err)
			}
			captured := <-result
			message, err := mail.ReadMessage(strings.NewReader(captured.Message))
			if err != nil {
				t.Fatal(err)
			}
			from, err := mail.ParseAddress(message.Header.Get("From"))
			if err != nil || from.Address != fixture.From || captured.From != "MAIL FROM:<"+fixture.From+">" || captured.User != fixture.User || captured.Password != fixture.Password || !captured.TLS || captured.Recipients != 1 {
				t.Fatalf("sender or credentials changed: envelope=%q header=%v user preserved=%v password preserved=%v err=%v", captured.From, from, captured.User == fixture.User, captured.Password == fixture.Password, err)
			}
		})
	}
}

func TestSMTPStoredSenderValidation(t *testing.T) {
	for _, from := range []string{"sender@\r\nexample.test", "sender@example.test\r\nBcc: other@example.test", "sender@\x00example.test", "sender@\xffexample.test"} {
		c := mailConfig{Host: "must-not-dial.invalid", Port: "465", From: from, Encryption: "ssl"}
		if err := deliverMail(context.Background(), c, []string{"receiver@example.test"}, "notify", "body", nil); err == nil || err.Error() != "smtp_header_rejected" {
			t.Fatal("malformed sender was not rejected before connection", err)
		}
	}
	for _, from := range []string{" sender@example.test ", "\tsender@example.test\t", "sender@example.test\r\n"} {
		if _, err := validateMail(map[string]string{"from": from}); err == nil {
			t.Fatal("new mail settings lost strict sender validation")
		}
	}
}
