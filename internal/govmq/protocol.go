package govmq

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type userError string

func (e userError) Error() string { return string(e) }

// DiagnosticMessage only exposes validated, actionable application errors.
// Driver errors can contain credentials, SQL or merchant data and stay private.
func DiagnosticMessage(err error) string {
	var ue userError
	if errors.As(err, &ue) {
		return ue.Error()
	}
	return "操作失败，请检查配置、数据库连接、历史订单与服务端日志"
}

var (
	signatureFieldPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	usernamePattern       = regexp.MustCompile(`^[A-Za-z0-9]{3,32}$`)
	integerPattern        = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)
	moneyPattern          = regexp.MustCompile(`^[0-9]{1,8}(\.[0-9]{1,2})?$`)
	controlPattern        = regexp.MustCompile(`[\x00-\x1f\x7f]`)
	recordPattern         = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
	timestampPattern      = regexp.MustCompile(`^[0-9]{10}([0-9]{3})?$`)
	eventPattern          = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
	monitorMemoPattern    = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)
	hostPattern           = regexp.MustCompile(`(?i)^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]*\.?$`)
)

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func validText(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }
func cleanText(s string) bool { return utf8.ValidString(s) && !controlPattern.MatchString(s) }

// Preserve Unicode whitespace in QR payloads, credentials and callback bodies.
func trimASCII(s string) string { return strings.Trim(s, " \t\n\r\x00\x0b") }
func cents(s string) (int64, error) {
	if !moneyPattern.MatchString(s) {
		return 0, userError("订单金额必须为 0.01 至 99999999.99 的两位小数")
	}
	a, b, _ := strings.Cut(s, ".")
	b = (b + "00")[:2]
	n, _ := strconv.ParseInt(a, 10, 64)
	fraction, _ := strconv.ParseInt(b, 10, 64)
	n = n*100 + fraction
	if n < 1 {
		return 0, userError("订单金额必须为 0.01 至 99999999.99 的两位小数")
	}
	return n, nil
}
func money(n int64) string   { return fmt.Sprintf("%d.%02d", n/100, n%100) }
func equal(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
func assertUnambiguous(m map[string]string) error {
	keys := []string{"pid", "out_trade_no", "type", "money", "name", "notify_url", "return_url", "sitename", "isHtml", "sign", "sign_type"}
	for k := range m {
		if !signatureFieldPattern.MatchString(k) {
			return userError("签名参数名格式错误")
		}
		keys = append(keys, regexp.QuoteMeta(k))
	}
	boundary := regexp.MustCompile(`&(?:` + strings.Join(keys, "|") + `)=`)
	for _, v := range m {
		if boundary.MatchString(v) {
			return userError("参数值包含有歧义的签名字段分隔符")
		}
	}
	return nil
}

func orderID(m map[string]string) (string, error) {
	id := m["orderId"]
	if id == "" || utf8.RuneCountInString(id) > 255 || !cleanText(id) {
		return "", userError("云端订单编号格式错误")
	}
	return id, nil
}
func recordID(m map[string]string) (int64, error) {
	id := m["id"]
	n, err := strconv.ParseInt(id, 10, 64)
	if !recordPattern.MatchString(id) || err != nil {
		return 0, userError("记录 ID 必须为 1 至 9223372036854775807 的整数")
	}
	return n, nil
}
func freshTimestamp(s string) bool {
	if !timestampPattern.MatchString(s) {
		return false
	}
	n, _ := strconv.ParseInt(s, 10, 64)
	if len(s) == 13 {
		n /= 1000
	}
	delta := time.Now().Unix() - n
	return delta >= -300 && delta <= 300
}
func canonicalIP(s string) (string, error) {
	ip := net.ParseIP(s)
	if ip == nil {
		return "", userError("请求地址无效")
	}
	return ip.String(), nil
}
func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip, err := canonicalIP(host)
	if err != nil {
		return "0.0.0.0"
	}
	return ip
}

func sha(s string) string { b := sha256.Sum256([]byte(s)); return hex.EncodeToString(b[:]) }
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func response(code int, msg string, data any) map[string]any {
	return map[string]any{"code": code, "msg": msg, "data": data}
}
func ok() map[string]any { return response(1, "成功", nil) }
func apiError(w http.ResponseWriter, err error) {
	var ue userError
	if errors.As(err, &ue) {
		writeJSON(w, 200, response(-1, ue.Error(), nil))
		return
	}
	message := "服务暂时不可用，请检查服务端日志"
	body := response(-1, message, nil)
	body["request_id"] = ensureRequestID(w)
	writeJSON(w, 500, body)
}
