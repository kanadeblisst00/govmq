// Package merchant implements canonical fields and signatures for payment requests and callbacks.
package merchant

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
)

func Mode(s string) string {
	if strings.ToUpper(strings.Trim(s, " \t\n\r\x00\x0b")) == "HMAC-SHA256" {
		return "HMAC-SHA256"
	}
	return "MD5"
}
func Supported(s string) bool {
	s = strings.ToUpper(strings.Trim(s, " \t\n\r\x00\x0b"))
	return s == "MD5" || s == "HMAC-SHA256"
}
func Canonical(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+m[k])
	}
	return strings.Join(parts, "&")
}
func SignPayload(payload, key, mode string) string {
	if Mode(mode) == "HMAC-SHA256" {
		h := hmac.New(sha256.New, []byte(key))
		h.Write([]byte(payload))
		return hex.EncodeToString(h.Sum(nil))
	}
	h := md5.Sum([]byte(payload + key))
	return hex.EncodeToString(h[:])
}
func Sign(m map[string]string, key, mode string) string { return SignPayload(Canonical(m), key, mode) }
