package govmq

import "context"

type orderPolicy struct {
	Minutes, MaxPending, Interval int64
}
type merchantConfig struct {
	PID, Key, DefaultQR string
}

func readMerchant(ctx context.Context, q queryer) (merchantConfig, error) {
	values, err := getSettings(ctx, q, "pid", "key", "wxpay")
	if err != nil {
		return merchantConfig{}, err
	}
	c := merchantConfig{textSetting(values, "pid", ""), textSetting(values, "key", ""), textSetting(values, "wxpay", "")}
	if c.Key == "" {
		return merchantConfig{}, userError("通讯密钥缺失，请检查配置并重新初始化")
	}
	return c, nil
}
func settingInteger(values map[string]*string, key string, low, high int64) (int64, error) {
	n, err := boundedInt(textSetting(values, key, ""), low, high)
	if err != nil {
		return 0, userError("设置项 " + key + " 无效，请在后台重新保存")
	}
	return n, nil
}
func readOrderPolicy(ctx context.Context, q queryer) (orderPolicy, error) {
	values, err := getSettings(ctx, q, "close", "pay_num", "time_interval")
	if err != nil {
		return orderPolicy{}, err
	}
	var p orderPolicy
	if p.Minutes, err = settingInteger(values, "close", 1, 525600); err != nil {
		return p, err
	}
	if p.MaxPending, err = settingInteger(values, "pay_num", 0, 2147483647); err != nil {
		return p, err
	}
	p.Interval, err = settingInteger(values, "time_interval", 0, 86400)
	return p, err
}
