package gateway

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestChatErrorsAreGermanAndNameTheField(t *testing.T) {
	url, _ := setup(t, nil)
	msg := func(content string) string {
		return `{"model":"chat","messages":[{"role":"user","content":` + content + `}]`
	}
	for _, c := range []struct {
		name, body, code, param, text string
		status                        int
	}{
		{"model fehlt", `{"messages":[{"role":"user","content":"x"}]}`, "invalid_request", "model", "Feld fehlt", 400},
		{"messages leer", `{"model":"chat","messages":[]}`, "invalid_request", "messages", "1 bis 1024", 400},
		{"presence_penalty", msg(`"x"`) + `,"presence_penalty":9}`, "invalid_request", "presence_penalty", "Ungültiger Wert", 400},
		{"frequency_penalty", msg(`"x"`) + `,"frequency_penalty":-9}`, "invalid_request", "frequency_penalty", "Ungültiger Wert", 400},
		{"json kaputt", "{\"model\":\n  \"chat\" SECRET", "invalid_request", "", "JSON nicht lesbar (Zeile 2,", 400},
		{"json abgeschnitten", `{"model":`, "invalid_request", "", "JSON nicht lesbar", 400},
		{"bild", msg(`[{"type":"text","text":"a"},{"type":"image_url","image_url":{"url":"X"}}]`) + `}`,
			"invalid_request", "messages[0].content[1]", "Bilder werden noch nicht unterstützt", 400},
		{"unbekanntes modell", `{"model":"nope","messages":[{"role":"user","content":"x"}]}`, "model_not_found", "", "bereit: chat", 404},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, body := post(t, url, "/v1/chat/completions", c.body)
			var out struct {
				Error struct {
					Message string  `json:"message"`
					Code    string  `json:"code"`
					Param   *string `json:"param"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(body), &out); err != nil {
				t.Fatal(err, body)
			}
			param := ""
			if out.Error.Param != nil {
				param = *out.Error.Param
			}
			if code != c.status || out.Error.Code != c.code || param != c.param || !strings.Contains(out.Error.Message, c.text) {
				t.Fatalf("got %d %+v param=%q", code, out.Error, param)
			}
			if strings.Contains(body, "SECRET") {
				t.Fatalf("hostile input echoed: %s", body)
			}
		})
	}
}
