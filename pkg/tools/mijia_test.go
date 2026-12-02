package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMijiaTool_ListQueryAndControl(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/mijia/devices":
			_, _ = w.Write([]byte(`{"success":true,"data":{"devices":[{"did":"123","name":"卧室温度计","room":"卧室"}],"scenes":[]}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/mijia/device/status":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["device_name"] != "卧室温度计" {
				http.Error(w, `{"success":false,"error":"unexpected device"}`, http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"success":true,"data":{"properties":{"temperature":{"value":23.5,"desc":"温度"}}}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/mijia/device/control":
			_, _ = w.Write([]byte(`{"success":true,"data":{"did":"123","prop_name":"on","value":true}}`))
		default:
			http.Error(w, `{"success":false,"error":"not found"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()

	tool := NewMijiaTool(srv.URL)

	resList := tool.Execute(context.Background(), map[string]any{"action": "list_devices"})
	if resList.IsError || !strings.Contains(resList.ForLLM, "卧室温度计") {
		t.Fatalf("list_devices unexpected: %+v", resList)
	}

	resStatus := tool.Execute(context.Background(), map[string]any{
		"action":      "get_status",
		"device_name": "卧室温度计",
	})
	if resStatus.IsError || !strings.Contains(resStatus.ForLLM, "23.5") {
		t.Fatalf("get_status unexpected: %+v", resStatus)
	}

	resCtrl := tool.Execute(context.Background(), map[string]any{
		"action":      "set_property",
		"device_name": "客厅灯",
		"prop_name":   "on",
		"value":       true,
	})
	if resCtrl.IsError {
		t.Fatalf("set_property unexpected error: %+v", resCtrl)
	}

	resBad := tool.Execute(context.Background(), map[string]any{"action": "unknown"})
	if !resBad.IsError {
		t.Fatalf("expected error for unknown action")
	}
}
