package govmq

import (
	"testing"
)

func TestSMTPPortSettingsRemainStrict(t *testing.T) {
	for _, port := range []string{"00465", "465junk", "465.9", "4.65e2", "00", "0", "65536"} {
		if _, err := validateMail(map[string]string{"host": "smtp.example", "port": port}); err == nil {
			t.Fatalf("new SMTP settings accepted legacy/invalid port %q", port)
		}
	}
}

func TestInvalidStoredPortFailsBeforeConnection(t *testing.T) {
	for _, port := range []string{"", "0465", "0", "465junk", "465.1", "+465", "4e2", "65536"} {
		err := deliverMail(t.Context(), mailConfig{Port: port, Encryption: "ssl"}, nil, "", "", nil)
		if err == nil || err.Error() != "smtp_port_rejected" {
			t.Error(port, err)
		}
	}
}
