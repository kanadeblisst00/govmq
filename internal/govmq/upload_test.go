package govmq

import (
	"bytes"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUploadBoundaries(t *testing.T) {
	a := integrationApp(t)
	cookie, sess := sessionBoundaryLogin(t, a)
	png, err := qrPNG("wxp://upload-last")
	if err != nil {
		t.Fatal(err)
	}
	t.Run("form_array", func(t *testing.T) {
		r := httptest.NewRequest("POST", "/admin/qr/decode", strings.NewReader("base64[]=image"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-CSRF-Token", sess.CSRF)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		wantCode(t, w, -1)
	})

	for _, kind := range []string{"empty_image", "oversized_image", "replaced_oversized_image", "oversized_body", "duplicate"} {
		t.Run(kind, func(t *testing.T) {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			file, err := writer.CreateFormFile("file", "qr.png")
			if err != nil {
				t.Fatal(err)
			}
			if kind == "duplicate" {
				if _, err := file.Write(png); err != nil {
					t.Fatal(err)
				}
			} else if kind != "empty_image" {
				size := maxImageBytes + 1
				if kind == "oversized_body" {
					size = maxRequestBytes + 1
				}
				if _, err := file.Write([]byte(strings.Repeat("x", size))); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "duplicate" || kind == "replaced_oversized_image" {
				file, err = writer.CreateFormFile("file", "last.png")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := file.Write(png); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("POST", "/admin/qr/decode", &body)
			r.Header.Set("Content-Type", writer.FormDataContentType())
			r.Header.Set("X-CSRF-Token", sess.CSRF)
			r.AddCookie(cookie)
			w := httptest.NewRecorder()
			a.ServeHTTP(w, r)
			wantCode(t, w, -1)
			if kind != "duplicate" {
				message := "图片体积过大，请压缩后重试"
				if kind == "empty_image" {
					message = "图片数据不能为空"
				}
				if decodeResponse(t, w)["msg"] != message {
					t.Fatal("image/body limit changed", w.Body.String())
				}
			}
		})
	}
}
