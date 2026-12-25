package govmq

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"
)

func validateSettings(m map[string]string) (map[string]string, error) {
	for _, k := range []string{"key", "close", "wxpay", "pid", "email", "timeInterval", "payNum", "bdNum"} {
		if _, ok := m[k]; !ok {
			return nil, userError("缺少配置字段：" + k)
		}
	}
	return validateSettingsPatch(m)
}

// MCP may update individual fields before the initial merchant setup is complete.
func validateSettingsPatch(m map[string]string) (map[string]string, error) {
	result := map[string]string{}
	if raw, ok := m["key"]; ok {
		key := trimASCII(raw)
		if key == "" {
			return nil, userError("通讯密钥不能为空")
		}
		if len(key) > 1024 || !cleanText(key) {
			return nil, userError("通讯密钥格式错误")
		}
		result["key"] = key
	}
	if raw, ok := m["pid"]; ok {
		pid := trimASCII(raw)
		if _, err := boundedInt(pid, 0, 9223372036854775807); err != nil {
			return nil, userError("商户 ID 必须为 0 至 9223372036854775807 的整数")
		}
		result["pid"] = pid
	}
	for _, f := range []struct {
		field, name string
		min, max    int64
	}{{"close", "close", 1, 525600}, {"timeInterval", "time_interval", 0, 86400}, {"payNum", "pay_num", 0, 2147483647}, {"bdNum", "bd_num", 0, 2147483647}} {
		raw, ok := m[f.field]
		if !ok {
			continue
		}
		v := trimASCII(raw)
		if _, err := boundedInt(v, f.min, f.max); err != nil {
			return nil, userError(fmt.Sprintf("%s 必须为 %d 至 %d 的整数", f.field, f.min, f.max))
		}
		result[f.name] = v
	}
	if raw, ok := m["wxpay"]; ok {
		wxpay := trimASCII(raw)
		if !cleanText(wxpay) || len([]rune(wxpay)) > 255 {
			return nil, userError("微信码必须为有效文本且不能超过 255 个字符")
		}
		result["wxpay"] = wxpay
	}
	if raw, ok := m["email"]; ok {
		email := trimASCII(raw)
		if email != "" && !validEmail(email) {
			return nil, userError("补单邮箱格式错误")
		}
		result["email"] = email
	}
	return result, nil
}
func validateMail(m map[string]string) (map[string]string, error) {
	result := map[string]string{}
	for field, maxLen := range map[string]int{"host": 253, "port": 5, "from_name": 100, "user_name": 254, "password": 1024, "from": 254} {
		v := m[field]
		if len(v) > maxLen || !cleanText(v) {
			return nil, userError("邮箱配置格式错误")
		}
		if field != "password" || v != "" {
			result["e_"+field] = v
		}
	}
	if mode, ok := m["encryption"]; ok {
		if mode != "ssl" && mode != "tls" {
			return nil, userError("SMTP 加密模式必须为 ssl 或 tls")
		}
		result["e_encryption"] = mode
	}
	host := result["e_host"]
	if host != "" && !validSMTPHost(host) {
		return nil, userError("SMTP 地址必须为主机名或 IP")
	}
	if host != "" || result["e_port"] != "" {
		port, err := smtpPort(result["e_port"])
		if err != nil || port < 1 || port > 65535 {
			return nil, userError("SMTP 端口必须为 1 至 65535")
		}
	}
	if from := result["e_from"]; from != "" && !validEmail(from) {
		return nil, userError("发件人邮箱格式错误")
	}
	return result, nil
}

func validSMTPHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	if len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if !regexp.MustCompile(`(?i)^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`).MatchString(label) {
			return false
		}
	}
	return true
}

func smtpPort(raw string) (int64, error) {
	return boundedInt(raw, 1, 65535)
}
func (a *App) settings(ctx context.Context) (any, error) {
	cfg, err := getSettings(ctx, a.Store.Pool, "user", "key", "lastheart", "lastpay", "jkstate", "close", "wxpay", "pid", "email", "time_interval", "pay_num", "bd_num")
	if err != nil {
		return nil, err
	}
	if textSetting(cfg, "key", "") == "" {
		return nil, userError("通讯密钥缺失，请检查配置并重新初始化")
	}
	cfg["jkstate"] = monitorState(cfg, time.Now().Unix())
	data := map[string]any{}
	for _, key := range []string{"user", "key", "lastheart", "lastpay", "jkstate", "close", "wxpay", "pid", "email"} {
		data[key] = cfg[key]
	}
	data["timeInterval"] = cfg["time_interval"]
	data["payNum"] = cfg["pay_num"]
	data["bdNum"] = cfg["bd_num"]
	return response(1, "成功", data), nil
}
func (a *App) emailSettings(ctx context.Context) (any, error) {
	cfg, err := getSettings(ctx, a.Store.Pool, "e_state", "e_host", "e_port", "e_from_name", "e_user_name", "e_password", "e_from", "e_encryption")
	if err != nil {
		return nil, err
	}
	return map[string]any{"code": 1, "msg": "获取成功", "state": cfg["e_state"], "host": cfg["e_host"], "port": cfg["e_port"], "encryption": textSetting(cfg, "e_encryption", "ssl"), "from_name": cfg["e_from_name"], "user_name": cfg["e_user_name"], "password": "", "passwordConfigured": textSetting(cfg, "e_password", "") != "", "from": cfg["e_from"]}, nil
}
