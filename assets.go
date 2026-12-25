// Package govmq embeds the web assets and schema in the standalone binary.
package govmq

import "embed"

//go:embed public/*.html public/*.ico public/admin/*.html public/css public/js public/layer public/layui public/payPage/*.css public/payPage/*.png public/payPage/*.jpg public/payPage/pay.tmpl database/*.sql
var Assets embed.FS
