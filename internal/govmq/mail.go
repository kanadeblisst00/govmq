package govmq

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"
)

func validEmail(s string) bool {
	if len(s) > 254 || !cleanText(s) {
		return false
	}
	for _, r := range s {
		if r > 127 {
			return false
		}
	}
	at := strings.LastIndexByte(s, '@')
	if at < 1 {
		return false
	}
	local, domain := s[:at], s[at+1:]
	if !validEmailLocal(local) {
		return false
	}
	if strings.HasPrefix(domain, "[") && strings.HasSuffix(domain, "]") {
		literal := domain[1 : len(domain)-1]
		if strings.HasPrefix(strings.ToLower(literal), "ipv6:") {
			ip := net.ParseIP(literal[5:])
			return ip != nil && strings.Contains(literal[5:], ":")
		}
		ip := net.ParseIP(literal)
		return ip != nil && ip.To4() != nil && !strings.Contains(literal, ":")
	}
	return !strings.HasSuffix(domain, ".") && hostPattern.MatchString(domain) && validSMTPHost(domain)
}

// Match the original FILTER_VALIDATE_EMAIL local-part rules: atoms and quoted
// atoms separated by dots, without comments, folding whitespace or Unicode.
func validEmailLocal(local string) bool {
	count := 0
	for i := 0; i < len(local); {
		if local[i] == '"' {
			i++
			closed := false
			for i < len(local) {
				c := local[i]
				i++
				if c == '"' {
					closed = true
					break
				}
				if c == '\\' {
					if i == len(local) {
						return false
					}
					i++
				} else if c == ' ' {
					return false
				}
				count++
			}
			if !closed {
				return false
			}
		} else {
			start := i
			for i < len(local) && local[i] != '.' {
				c := local[i]
				if !(c == '!' || c >= '#' && c <= '\'' || c == '*' || c == '+' || c == '-' || c >= '/' && c <= '9' || c == '=' || c == '?' || c >= '^' && c <= '~' || c >= 'A' && c <= 'Z') {
					return false
				}
				i++
				count++
			}
			if start == i {
				return false
			}
		}
		if i == len(local) {
			return count <= 64
		}
		if local[i] != '.' {
			return false
		}
		i++
		count++
		if i == len(local) {
			return false
		}
	}
	return false
}

type loginAuth struct {
	user, password string
	step           int
}

func (a *loginAuth) Start(info *smtp.ServerInfo) (string, []byte, error) {
	if !info.TLS {
		return "", nil, errors.New("smtp_tls_required")
	}
	return "LOGIN", nil, nil
}
func (a *loginAuth) Next(_ []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	switch a.step {
	case 1:
		return []byte(a.user), nil
	case 2:
		return []byte(a.password), nil
	}
	return nil, errors.New("smtp_auth_rejected")
}

type mailConfig struct{ Host, Port, Name, User, Password, From, Encryption string }

func (a *App) sendMail(ctx context.Context, to []string, subject, content string) (bool, error) {
	cfg, err := getSettings(ctx, a.Store.Pool, "e_host", "e_port", "e_from_name", "e_user_name", "e_password", "e_from", "e_encryption")
	if err != nil {
		return false, err
	}
	c := mailConfig{textSetting(cfg, "e_host", ""), textSetting(cfg, "e_port", "465"), textSetting(cfg, "e_from_name", "System"), textSetting(cfg, "e_user_name", ""), textSetting(cfg, "e_password", ""), textSetting(cfg, "e_from", ""), textSetting(cfg, "e_encryption", "ssl")}
	if c.Host == "" || c.Host == "0" || c.User == "" || c.User == "0" {
		return false, nil
	}
	if c.Port == "" || c.Port == "0" {
		c.Port = "465"
	}
	if c.Name == "" || c.Name == "0" {
		c.Name = "System"
	}
	if c.From == "" || c.From == "0" {
		c.From = c.User
	}
	err = deliverMail(ctx, c, to, subject, content, nil)
	return err == nil, err
}

// tlsConfig is only injectable by local tests; production always verifies the chain
// and the raw hostname/IP (IPv6 brackets belong to the socket address only).
func deliverMail(ctx context.Context, c mailConfig, to []string, subject, content string, tlsConfig *tls.Config) error {
	if c.Encryption != "ssl" && c.Encryption != "tls" {
		return errors.New("smtp_encryption_rejected")
	}
	port, err := smtpPort(c.Port)
	if err != nil {
		return errors.New("smtp_port_rejected")
	}
	// PHPMailer preSend trims the stored envelope/header sender, while SMTP
	// authentication credentials retain their original whitespace.
	c.From = trimASCII(c.From)
	if !validEmail(c.From) || !cleanText(c.Name) || !cleanText(subject) {
		return errors.New("smtp_header_rejected")
	}
	recipients := []string{}
	seen := map[string]bool{}
	for _, addr := range to {
		addr = trimASCII(addr)
		if addr != "" {
			if !validEmail(addr) {
				return errors.New("smtp_recipient_rejected")
			}
			if key := strings.ToLower(addr); !seen[key] {
				seen[key] = true
				recipients = append(recipients, addr)
			}
		}
	}
	if len(recipients) == 0 {
		return errors.New("smtp_recipient_rejected")
	}
	conf := &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}
	if tlsConfig != nil {
		conf = tlsConfig.Clone()
		conf.ServerName = c.Host
	}
	address := net.JoinHostPort(c.Host, fmt.Sprint(port))
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return errors.New("smtp_connection_failed")
	}
	defer conn.Close()
	deadline := time.Now().Add(10 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	if c.Encryption == "ssl" {
		secure := tls.Client(conn, conf)
		if err = secure.HandshakeContext(ctx); err != nil {
			return errors.New("smtp_tls_failed")
		}
		conn = secure
	}
	client, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		return errors.New("smtp_protocol_failed")
	}
	defer client.Close()
	if c.Encryption == "tls" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("smtp_starttls_required")
		}
		if err = client.StartTLS(conf); err != nil {
			return errors.New("smtp_tls_failed")
		}
	}
	_, advertised := client.Extension("AUTH")
	mechanisms := map[string]bool{}
	for _, mechanism := range strings.Fields(strings.ToUpper(advertised)) {
		mechanisms[mechanism] = true
	}
	var auth smtp.Auth
	switch {
	case mechanisms["CRAM-MD5"]:
		auth = smtp.CRAMMD5Auth(c.User, c.Password)
	case mechanisms["LOGIN"]:
		auth = &loginAuth{user: c.User, password: c.Password}
	case mechanisms["PLAIN"]:
		auth = smtp.PlainAuth("", c.User, c.Password, c.Host)
	default:
		return errors.New("smtp_auth_failed")
	}
	if err = client.Auth(auth); err != nil {
		return errors.New("smtp_auth_failed")
	}
	if err = client.Mail(c.From); err != nil {
		return errors.New("smtp_sender_failed")
	}
	accepted := 0
	rejected := false
	for _, addr := range recipients {
		if err = client.Rcpt(addr); err != nil {
			rejected = true
		} else {
			accepted++
		}
	}
	if accepted == 0 {
		return errors.New("smtp_recipient_failed")
	}
	writer, err := client.Data()
	if err != nil {
		return errors.New("smtp_data_failed")
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(content))
	var body strings.Builder
	for len(encoded) > 76 {
		body.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	body.WriteString(encoded + "\r\n")
	from := (&mail.Address{Name: c.Name, Address: c.From}).String()
	message := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n%s", from, strings.Join(recipients, ", "), mime.QEncoding.Encode("UTF-8", subject), time.Now().Format(time.RFC1123Z), body.String())
	if _, err = writer.Write([]byte(message)); err != nil {
		return errors.New("smtp_data_failed")
	}
	if err = writer.Close(); err != nil {
		return errors.New("smtp_data_failed")
	}
	_ = client.Quit() // DATA acceptance determines delivery; PHP ignored QUIT failures.
	if rejected {
		return errors.New("smtp_recipient_failed")
	}
	return nil
}
