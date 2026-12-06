package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// cliError is an error answer of the Zentrale; Error() is the German text shown to the user.
type cliError struct {
	status  int
	code    string
	msg     string
	files   []string // the candidates of hub_ambiguous
	usedBy  []string // the servers, plans and grants that keep a model (hub_model_in_use)
	devices []string // the servers to choose from (device_required)
}

// cliErrorTexts mirror the dashboard texts (internal/webui/assets/app.js) and FEHLERCODES.md.
var cliErrorTexts = map[string]string{
	"invalid_api_key":   "Der API-Schlüssel wird nicht akzeptiert. Prüfen Sie KI_BASIS_API_KEY.",
	"key_revoked":       "Der API-Schlüssel wurde widerrufen.",
	"admin_required":    "Dieser Befehl braucht einen Administratorschlüssel (KI_BASIS_API_KEY).",
	"model_not_found":   "Das Modell ist nicht vorhanden. „ki-basis ls“ zeigt die bereiten Modelle.",
	"model_busy":        "Alle Plätze sind belegt. Bitte später erneut versuchen.",
	"model_unavailable": "Für dieses Modell ist gerade kein Server bereit. Zustand im Dashboard prüfen.",
	"model_loading":     "Das Modell lädt noch. Bitte gleich erneut versuchen.",
	"context_too_large": "Der Verlauf ist zu lang für das Modell.",
	"hub_ref_invalid":   "Ungültige Referenz. Erlaubt ist hf.co/<Konto>/<Repository>[:<Quantisierung>].",
	"hub_not_found":     "Das Repository wurde bei Hugging Face nicht gefunden.",
	"hub_no_match": "Keine passende GGUF-Datei gefunden. Quantisierung oder Dateiname prüfen " +
		"(geteilte Dateien werden nicht unterstützt).",
	"hub_ambiguous":         "Mehrere Dateien passen. Bitte mit --datei eine auswählen.",
	"hub_gated":             "Das Repository verlangt eine Zustimmung bei Hugging Face und kann nicht geladen werden.",
	"hub_missing_integrity": "Für diese Datei liefert Hugging Face keine Prüfsumme. Sie kann nicht freigegeben werden.",
	"hub_approval_required": "Die Prüfsumme stimmt nicht mit der Freigabe überein. Bitte erneut prüfen.",
	"hub_alias_taken":       "Der Modellname ist bereits vergeben (anderes Modell oder andere Datei).",
	"catalog_invalid":       "Hugging Face lieferte unerwartete Daten. Später erneut versuchen.",
	"catalog_unreachable":   "Hugging Face ist nicht erreichbar. Netzwerkzugang der Zentrale prüfen.",
	"hub_license_unconfirmed": "Die Lizenz des Modells ist unbekannt. Mit --lizenz-unbekannt-ok freigeben, " +
		"wenn Sie die Lizenz selbst geprüft haben.",
	"hub_private":         "Das Repository ist privat oder unbekannt.",
	"hub_quant_mismatch":  "Die Datei passt nicht zur genannten Quantisierung. Quantisierung oder --datei prüfen.",
	"hub_model_in_use":    "Das Modell wird noch von Servern, Plänen oder Platzfreigaben verwendet. Erst dort entfernen.",
	"hub_model_not_found": "Es gibt kein Bibliotheksmodell mit diesem Namen. Katalogmodelle lassen sich nicht entfernen.",
	"hub_models_disabled": "Der Server lehnt Modelle der offenen Bibliothek ab (Agentenfenster, „Erweiterte Einstellungen“).",
	"device_required":     "Es gibt mehrere Server. Bitte mit --geraet einen auswählen.",
	"no_device":           "Noch kein Server angemeldet. Zuerst im Dashboard „Server hinzufügen“ ausführen.",
	"device_not_found":    "Diesen Server gibt es nicht. „--geraet“ prüfen.",
	"model_not_in_catalog": "Dieses Modell steht weder im Katalog noch in der Bibliothek. " +
		"Hugging-Face-Modelle mit „ki-basis pull hf.co/<konto>/<repo>“ holen.",
	"no_free_slot":            "Alle Modellplätze des Servers sind belegt. Erst ein Modell mit „ki-basis rm“ oder im Dashboard entfernen.",
	"slot_grant_failed":       "Der Auftrag für einen weiteren Modellplatz ist fehlgeschlagen. Im Dashboard wiederholen oder verwerfen.",
	"existing_model_required": "Lokale Modelle lassen sich nur im Dashboard mit Dateipfad bereitstellen.",
}

func (e *cliError) Error() string {
	if text, ok := cliErrorTexts[e.code]; ok {
		return text
	}
	if e.msg != "" { // the Ollama endpoints already answer in German
		return e.msg
	}
	return fmt.Sprintf("Die Zentrale hat die Anfrage abgelehnt (HTTP %d).", e.status)
}

// parseCLIError reads {"error":"text"}, {"error":{"code","message"}} and the hub body {"error":"code","files":[...]}.
func parseCLIError(status int, body []byte) *cliError {
	e := &cliError{status: status}
	var v struct {
		Error   json.RawMessage `json:"error"`
		Files   []string        `json:"files"`
		UsedBy  []string        `json:"used_by"`
		Devices []string        `json:"devices"`
	}
	if json.Unmarshal(body, &v) != nil {
		return e
	}
	e.files, e.usedBy, e.devices = v.Files, v.UsedBy, v.Devices
	var text string
	var obj struct{ Code, Message string }
	switch {
	case json.Unmarshal(v.Error, &text) == nil:
		if _, known := cliErrorTexts[text]; known {
			e.code = text
		} else {
			e.msg = text
		}
	case json.Unmarshal(v.Error, &obj) == nil:
		e.code, e.msg = obj.Code, obj.Message
	}
	return e
}

// call sends one JSON request; a status of 300 or more becomes an *cliError. The caller closes the body.
func (c *cliConn) call(ctx context.Context, method, path string, payload any) (*http.Response, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, c.connectionError(err)
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, parseCLIError(resp.StatusCode, raw)
	}
	return resp, nil
}

// callJSON is call for small answers decoded into out (nil: ignored).
func (c *cliConn) callJSON(ctx context.Context, method, path string, payload, out any) error {
	resp, err := c.call(ctx, method, path, payload)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		return nil
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out); err != nil {
		return fmt.Errorf("unerwartete Antwort der Zentrale: %w", err)
	}
	return nil
}
