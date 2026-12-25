package govmq

import (
	"io"
	"mime"
	"net/http"
)

func decodeUpload(r *http.Request) (string, error) {
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind == "application/x-www-form-urlencoded" {
		fields, err := parameters(r, "base64")
		if err != nil {
			return "", err
		}
		if fields["base64"] == "" {
			return "", userError("请求参数为空")
		}
		return decodeBase64(fields["base64"])
	}
	if kind != "multipart/form-data" {
		return "", userError("请求参数为空")
	}
	reader, err := r.MultipartReader()
	if err != nil {
		return "", userError("参数格式错误")
	}
	var name string
	var data []byte
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", userError("图片体积过大，请压缩后重试")
		}
		key := part.FormName()
		if name != "" || !(key == "file" && part.FileName() != "" || key == "base64" && part.FileName() == "") {
			return "", userError("请提供单个二维码文件或 base64 字段")
		}
		name = key
		limit := int64(maxImageBytes)
		if name == "base64" {
			limit = maxRequestBytes
		}
		data, err = io.ReadAll(io.LimitReader(part, limit+1))
		part.Close()
		if err != nil || int64(len(data)) > limit {
			return "", userError("图片体积过大，请压缩后重试")
		}
	}
	switch name {
	case "base64":
		return decodeBase64(string(data))
	case "file":
		return decodeQR(data)
	default:
		return "", userError("请求参数为空")
	}
}
