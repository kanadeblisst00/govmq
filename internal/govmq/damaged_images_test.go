package govmq

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

type qrDecodeExpectation struct {
	Code      int
	Msg, Data string
}

func checkQRResult(t *testing.T, want qrDecodeExpectation, got string, err error) {
	t.Helper()
	if want.Code == 1 {
		if err != nil || got != want.Data {
			t.Fatalf("decoded QR differs from fixture: text=%q error=%v want=%q", got, err, want.Data)
		}
	} else if err == nil || err.Error() != want.Msg || got != want.Data {
		t.Fatalf("QR error differs from fixture: text=%q error=%v want=%s", got, err, want.Msg)
	}
}

// A damaged image must be rejected with a public error. Native decoders may
// reject the header or the pixel stream. Valid QR payloads remain exact.
func imageExpectation(want qrDecodeExpectation, message string) qrDecodeExpectation {
	if want.Code == -1 {
		switch message {
		case "仅支持图片文件", "图片尺寸过大，请缩小后重试", "图片无法解析，请确认上传的是有效二维码图片", "未识别到二维码":
			want.Msg = message
		}
	}
	return want
}

func TestDamagedImageResults(t *testing.T) {
	raw, err := os.ReadFile("testdata/php-damaged-images.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Name, Blob string
		Decoded    qrDecodeExpectation
	}
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, f := range fixtures {
		t.Run(f.Name, func(t *testing.T) {
			blob, err := base64.StdEncoding.DecodeString(f.Blob)
			if err != nil {
				t.Fatal(err)
			}
			got, err := decodeQR(blob)
			want := f.Decoded
			if err != nil {
				want = imageExpectation(want, err.Error())
			}
			checkQRResult(t, want, got, err)
		})
	}
}

func TestBase64ImageResults(t *testing.T) {
	raw, err := os.ReadFile("testdata/php-base64-images.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Name, Base64 string
		Decoded      qrDecodeExpectation
	}
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, f := range fixtures {
		t.Run(f.Name, func(t *testing.T) {
			got, err := decodeBase64(f.Base64)
			checkQRResult(t, f.Decoded, got, err)
		})
	}
}

func TestImageBoundaryHTTPResponsesAndRecovery(t *testing.T) {
	a := integrationApp(t)
	cookie, s := sessionBoundaryLogin(t, a)
	before := orderTransactionSnapshot(t, a)
	settings := scalarTest(t, a, "SELECT jsonb_object_agg(vkey,vvalue)::text FROM setting")
	check := func(t *testing.T, w *httptest.ResponseRecorder, want qrDecodeExpectation, damaged bool) {
		t.Helper()
		got := decodeResponse(t, w)
		if damaged {
			msg, _ := got["msg"].(string)
			want = imageExpectation(want, msg)
		}
		if w.Code != http.StatusOK || got["code"] != float64(want.Code) || got["msg"] != want.Msg || got["data"] != want.Data || len(got) != 3 {
			t.Fatal("HTTP image result differs from fixture", w.Code, got, want)
		}
	}
	raw, err := os.ReadFile("testdata/php-damaged-images.json")
	if err != nil {
		t.Fatal(err)
	}
	var images []struct {
		Name, Blob string
		Decoded    qrDecodeExpectation
	}
	if err := json.Unmarshal(raw, &images); err != nil {
		t.Fatal(err)
	}
	for _, f := range images {
		for _, mode := range []string{"base64", "upload"} {
			t.Run(f.Name+"/"+mode, func(t *testing.T) {
				if mode == "base64" {
					check(t, requestTest(a, "POST", "/admin/qr/decode", map[string]string{"base64": f.Blob}, cookie, s.CSRF), f.Decoded, true)
					return
				}
				blob, err := base64.StdEncoding.DecodeString(f.Blob)
				if err != nil {
					t.Fatal(err)
				}
				var body bytes.Buffer
				writer := multipart.NewWriter(&body)
				part, err := writer.CreateFormFile("file", "synthetic-image.bin")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := part.Write(blob); err != nil {
					t.Fatal(err)
				}
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				r := httptest.NewRequest("POST", "/admin/qr/decode", &body)
				r.Header.Set("Content-Type", writer.FormDataContentType())
				r.Header.Set("X-CSRF-Token", s.CSRF)
				r.AddCookie(cookie)
				w := httptest.NewRecorder()
				a.ServeHTTP(w, r)
				check(t, w, f.Decoded, true)
			})
		}
	}
	raw, err = os.ReadFile("testdata/php-base64-images.json")
	if err != nil {
		t.Fatal(err)
	}
	var encodings []struct {
		Name, Base64 string
		Decoded      qrDecodeExpectation
	}
	if err := json.Unmarshal(raw, &encodings); err != nil {
		t.Fatal(err)
	}
	for _, f := range encodings {
		t.Run(f.Name+"/native_base64", func(t *testing.T) {
			want := f.Decoded
			if !validText(f.Base64) {
				want = qrDecodeExpectation{Code: -1, Msg: "参数必须为不含空字节的有效 UTF-8 文本"}
			}
			if f.Base64 == "" || f.Base64 == "0" {
				want = qrDecodeExpectation{Code: -1, Msg: "请求参数为空"}
			}
			check(t, requestTest(a, "POST", "/admin/qr/decode", map[string]string{"base64": f.Base64}, cookie, s.CSRF), want, false)
		})
	}
	if orderTransactionSnapshot(t, a) != before || scalarTest(t, a, "SELECT jsonb_object_agg(vkey,vvalue)::text FROM setting") != settings {
		t.Fatal("image decoding changed orders or settings")
	}
	// All failure cases above must release the decode slot and keep the valid
	// authenticated session usable for the next successful request.
	qr, err := qrPNG("wxp://after-damaged-images")
	if err != nil {
		t.Fatal(err)
	}
	check(t, requestTest(a, "POST", "/admin/qr/decode", map[string]string{"base64": base64.StdEncoding.EncodeToString(qr)}, cookie, s.CSRF), qrDecodeExpectation{Code: 1, Msg: "识别成功", Data: "wxp://after-damaged-images"}, false)
}

func TestXBMUploadAndBase64FailureContract(t *testing.T) {
	a := integrationApp(t)
	cookie, s := sessionBoundaryLogin(t, a)
	blob, err := os.ReadFile("testdata/qr-legacy.xbm")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"upload", "base64"} {
		t.Run(mode, func(t *testing.T) {
			w := httptest.NewRecorder()
			if mode == "base64" {
				w = requestTest(a, "POST", "/admin/qr/decode", map[string]string{"base64": base64.StdEncoding.EncodeToString(blob)}, cookie, s.CSRF)
			} else {
				var body bytes.Buffer
				writer := multipart.NewWriter(&body)
				part, err := writer.CreateFormFile("file", "synthetic.xbm")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := part.Write(blob); err != nil {
					t.Fatal(err)
				}
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				r := httptest.NewRequest("POST", "/admin/qr/decode", &body)
				r.Header.Set("Content-Type", writer.FormDataContentType())
				r.Header.Set("X-CSRF-Token", s.CSRF)
				r.AddCookie(cookie)
				a.ServeHTTP(w, r)
			}
			got := decodeResponse(t, w)
			if w.Code != 200 || got["code"] != float64(-1) || got["msg"] != "仅支持图片文件" || got["data"] != "" {
				t.Fatal("unsupported XBM accepted or wrong failure response", w.Code, got)
			}
		})
	}
}

func TestRasterLimits(t *testing.T) {
	for _, tc := range []struct {
		w, h int
		ok   bool
	}{
		{6000, 2000, true}, {6000, 2001, false}, {6001, 1, false}, {1, 6001, false}, {0, 1, false}, {1, 0, false},
	} {
		if rasterDimensions(tc.w, tc.h) != tc.ok {
			t.Errorf("unexpected size decision for %dx%d", tc.w, tc.h)
		}
	}
}
