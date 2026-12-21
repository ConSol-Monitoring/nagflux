package nagflux

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ConSol-Monitoring/nagflux/pkg/config"
)

func TestPrintablePrintForInfluxDBSanitizesInput(t *testing.T) {
	printable := &Printable{
		Table:     "metrics",
		Timestamp: "1700000000000",
		tags:      map[string]string{"host": "web,01"},
		fields:    map[string]string{"value": "1.0\nforged,host=evil 9.9"},
	}

	result := printable.PrintForInfluxDB("0.9")
	expected := `metrics,host=web\,01 value=1.0\nforged\,host\=evil\ 9.9 1700000000000`
	if result != expected {
		t.Fatalf("unexpected influx line: got %q, want %q", result, expected)
	}
	if strings.Contains(result, "\n") {
		t.Fatalf("influx line must not contain newlines: %q", result)
	}
}

func TestPrintablePrintForElasticsearchEscapesValues(t *testing.T) {
	config.InitConfigFromString("[ElasticsearchGlobal]\nIndexRotation = \"monthly\"\n")
	printable := &Printable{
		Table:     `metrics"`,
		Timestamp: "1700000000000",
		tags:      map[string]string{"k": `x","evil":"y`},
		fields:    map[string]string{"value": `x"injected`, "multi": "1.0\nforged"},
	}

	result := printable.PrintForElasticsearch("2.1", "nagflux")
	lines := strings.Split(strings.TrimSpace(result), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected head and document lines, got %q", result)
	}

	var head map[string]map[string]string
	if err := json.Unmarshal([]byte(lines[0]), &head); err != nil {
		t.Fatalf("invalid bulk head JSON: %v: %q", err, lines[0])
	}
	if head["index"]["_type"] != `metrics"` {
		t.Fatalf("unexpected _type: %q", head["index"]["_type"])
	}

	var data map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &data); err != nil {
		t.Fatalf("invalid document JSON: %v: %q", err, lines[1])
	}
	if _, ok := data["evil"]; ok {
		t.Fatalf("injected field found in document: %#v", data)
	}
	if data["k"] != `x","evil":"y` {
		t.Fatalf("unexpected tag value: %#v", data["k"])
	}
	if data["value"] != `x"injected` {
		t.Fatalf("unexpected field value: %#v", data["value"])
	}
	if data["multi"] != "1.0\nforged" {
		t.Fatalf("unexpected multiline field value: %#v", data["multi"])
	}
	if data["timestamp"] != float64(1700000000000) {
		t.Fatalf("unexpected timestamp: %#v", data["timestamp"])
	}
}
