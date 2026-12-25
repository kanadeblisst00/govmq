// Package web decodes HTTP inputs without changing the method or signed field names.
package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const MaxRequestBytes = 8 << 20

var malformed = errors.New("参数格式错误")
var nonScalar = errors.New("参数必须为字符串或数字")

type field struct {
	value  string
	number bool
}
type fields map[string]field

func (m fields) add(k string, f field) error {
	if k == "" || strings.ContainsAny(k, "[]") {
		return nonScalar
	}
	if !utf8.ValidString(k) || !utf8.ValidString(f.value) || strings.ContainsRune(k, 0) || strings.ContainsRune(f.value, 0) {
		return errors.New("参数必须为不含空字节的有效 UTF-8 文本")
	}
	if _, ok := m[k]; ok {
		return errors.New("请求中存在重复参数")
	}
	m[k] = f
	return nil
}

func (m fields) form(raw string) error {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return malformed
	}
	for key, group := range values {
		for _, value := range group {
			if err := m.add(key, field{value: value}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m fields) json(raw []byte) error {
	if !utf8.Valid(raw) || !validJSONUnicode(raw) {
		return malformed
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if t, e := d.Token(); e != nil || t != json.Delim('{') {
		return malformed
	}
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok {
			return malformed
		}
		tok, err := d.Token()
		if err != nil {
			return malformed
		}
		var f field
		switch v := tok.(type) {
		case string:
			f.value = v
		case json.Number:
			f = field{v.String(), true}
		default:
			return nonScalar
		}
		if err = m.add(name, f); err != nil {
			return err
		}
	}
	if t, e := d.Token(); e != nil || t != json.Delim('}') {
		return malformed
	}
	if _, err := d.Token(); err != io.EOF {
		return malformed
	}
	return nil
}

func (m fields) body(r *http.Request) error {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil && r.ContentLength == 0 && r.Header.Get("Content-Type") == "" {
		return nil
	}
	if err != nil {
		return malformed
	}
	if kind == "multipart/form-data" {
		reader, err := r.MultipartReader()
		if err != nil {
			return malformed
		}
		for {
			part, err := reader.NextRawPart()
			if err == io.EOF {
				return nil
			}
			if err != nil || part.FileName() != "" {
				return malformed
			}
			b, err := io.ReadAll(part)
			part.Close()
			if err != nil {
				return malformed
			}
			if err = m.add(part.FormName(), field{value: string(b)}); err != nil {
				return err
			}
		}
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return malformed
	}
	switch {
	case kind == "application/json" || strings.HasSuffix(kind, "+json"):
		return m.json(raw)
	case kind == "application/x-www-form-urlencoded":
		return m.form(string(raw))
	default:
		return malformed
	}
}

// Parameters accepts either a merged query and body or a POST-only text whitelist.
func Parameters(r *http.Request, only ...string) (map[string]string, error) {
	if r.Method != "GET" && r.Method != "POST" {
		return nil, errors.New("仅支持 GET 或 POST")
	}
	m := fields{}
	if len(only) == 0 {
		if err := m.form(r.URL.RawQuery); err != nil {
			return nil, err
		}
	} else if r.Method != "POST" {
		return nil, malformed
	}
	if r.Method == "POST" {
		body := fields{}
		if err := body.body(r); err != nil {
			return nil, err
		}
		for k, f := range body {
			if len(only) > 0 {
				if !slices.Contains(only, k) {
					continue
				}
				if f.number {
					return nil, nonScalar
				}
			}
			if prev, ok := m[k]; ok && prev != f {
				return nil, errors.New("GET 与 POST 存在冲突参数")
			}
			m[k] = f
		}
	}
	out := make(map[string]string, len(m))
	for k, f := range m {
		out[k] = f.value
	}
	return out, nil
}

// Reject isolated surrogate escapes before encoding/json can replace their value.
func validJSONUnicode(raw []byte) bool {
	quoted := false
	depth := 0
	for i := 0; i < len(raw); i++ {
		if raw[i] == '"' {
			quoted = !quoted
			continue
		}
		if !quoted {
			switch raw[i] {
			case '[', '{':
				depth++
				if depth >= 512 {
					return false
				}
			case ']', '}':
				depth--
			}
		}
		if !quoted || raw[i] != '\\' {
			continue
		}
		i++
		if i >= len(raw) || raw[i] != 'u' {
			continue
		}
		if i+5 > len(raw) {
			return false
		}
		n, err := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		if err != nil || n >= 0xdc00 && n <= 0xdfff {
			return false
		}
		if n >= 0xd800 && n <= 0xdbff {
			if i+11 > len(raw) || raw[i+5] != '\\' || raw[i+6] != 'u' {
				return false
			}
			low, err := strconv.ParseUint(string(raw[i+7:i+11]), 16, 16)
			if err != nil || low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 10
		} else {
			i += 4
		}
	}
	return true
}
