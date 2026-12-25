package govmq

import (
	"net/http"
	"net/netip"
	"strings"
)

func (c Config) trustedProxies() ([]netip.Prefix, error) {
	if strings.TrimSpace(c.TrustedProxyCIDRs) == "" {
		return nil, nil
	}
	items := strings.Split(c.TrustedProxyCIDRs, ",")
	if len(items) > 32 {
		return nil, userError("TRUSTED_PROXY_CIDRS 最多配置 32 个网段")
	}
	prefixes := make([]netip.Prefix, 0, len(items))
	for _, item := range items {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(item))
		if err != nil || prefix.Bits() == 0 {
			return nil, userError("TRUSTED_PROXY_CIDRS 必须为明确的 CIDR 网段，不能信任所有地址")
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return prefixes, nil
}

func forwardedClientIP(r *http.Request, trusted []netip.Prefix) string {
	peer := remoteIP(r)
	contains := func(addr netip.Addr) bool {
		for _, prefix := range trusted {
			if prefix.Contains(addr.Unmap()) {
				return true
			}
		}
		return false
	}
	address, err := netip.ParseAddr(peer)
	if err != nil || !contains(address) {
		return peer
	}
	forwarded := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	if forwarded == "" || len(forwarded) > 4096 {
		return peer
	}
	chain := strings.Split(forwarded, ",")
	if len(chain) > 32 {
		return peer
	}
	// Walk right to left from the trusted TCP peer; ignore spoofed prefixes
	// beyond the first untrusted address.
	for i := len(chain) - 1; i >= 0; i-- {
		address, err = netip.ParseAddr(strings.TrimSpace(chain[i]))
		if err != nil || address.Zone() != "" {
			return peer
		}
		address = address.Unmap()
		if !contains(address) || i == 0 {
			return address.String()
		}
	}
	return peer
}

func (a *App) clientIP(r *http.Request) string {
	trusted, err := a.Store.Config.trustedProxies()
	if err != nil {
		return remoteIP(r)
	}
	return forwardedClientIP(r, trusted)
}
