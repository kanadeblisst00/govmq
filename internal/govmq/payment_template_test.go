package govmq

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"testing"

	assets "govmq"
)

// Check the JavaScript that browsers receive, including all conditional template
// branches, rather than only testing payment-status.js in isolation.
func TestRenderedPaymentLifecycle(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		if os.Getenv("VMQ_REQUIRE_JS") == "1" {
			t.Fatal("node required to validate rendered payment scripts")
		}
		t.Skip("node required to validate rendered payment scripts")
	}
	a, err := NewApp(&Store{}, assets.Assets)
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []int{-1, 0, 1, 2} {
		for _, mobile := range []bool{false, true} {
			for _, voice := range []bool{false, true} {
				name := strconv.Itoa(state) + "/mobile=" + strconv.FormatBool(mobile) + "/voice=" + strconv.FormatBool(voice)
				t.Run(name, func(t *testing.T) {
					o := &Order{OrderID: "20261011123456123456789987654321", State: state, Type: 1, Price: "19.99", ReallyPrice: "19.98", PayURL: "wxp://原文?a=1&b=two+words#尾%25'", Param: "site_<script>alert('x')</script>"}
					var rendered bytes.Buffer
					data := map[string]any{"Order": o, "Expired": state == -1, "IsWechat": true, "QRContent": o.PayURL, "Created": "2026-10-11 12:34:56", "Pending": state == 0, "Mobile": mobile, "Voice": state == 0 && voice, "Payment": map[string]any{"orderId": o.OrderID, "state": state, "remainingSeconds": 300}}
					if err := a.PayTemplate.Execute(&rendered, data); err != nil {
						t.Fatal(err)
					}
					fixture, err := json.Marshal(map[string]any{"html": rendered.String(), "orderId": o.OrderID, "state": state})
					if err != nil {
						t.Fatal(err)
					}
					cmd := exec.Command("node", "../../tests/frontend-rendered-payment.js")
					cmd.Stdin = bytes.NewReader(fixture)
					if output, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("rendered payment script failed: %v\n%s", err, output)
					}
				})
			}
		}
	}
}
