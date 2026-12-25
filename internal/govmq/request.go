package govmq

import (
	"net/http"
	"strings"
	"govmq/internal/web"
)

const maxRequestBytes = web.MaxRequestBytes

func parameters(r *http.Request, keys ...string) (map[string]string, error) {
	m, err := web.Parameters(r, keys...)
	if err != nil {
		return nil, userError(err.Error())
	}
	return m, nil
}
func requestIsAjax(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("X-Requested-With"), "XMLHttpRequest")
}
