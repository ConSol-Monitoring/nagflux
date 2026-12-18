package influx

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ConSol-Monitoring/nagflux/pkg/data"
	"github.com/ConSol-Monitoring/nagflux/pkg/logging"
)

func TestSendDataRedactsCredentialsInLog(t *testing.T) {
	const secret = "SUPERSECRET"
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	connection := server.URL + "/write?precision=ms&u=root&p=" + secret + "&db=nagflux"
	server.Close()

	logFile := filepath.Join(t.TempDir(), "nagflux.log")
	logging.InitLogger(logFile, "INFO")
	worker := &Worker{
		connection: connection,
		log:        logging.GetLogger(),
		version:    "1.0",
		httpClient: http.Client{Timeout: time.Second},
		target:     data.Target{Name: "test", Datatype: data.InfluxDB},
	}

	if err := worker.sendData([]byte("metrics,host=h value=1\n"), true); err == nil {
		t.Fatal("expected transport error")
	}

	content, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(content)
	if strings.Contains(logText, secret) {
		t.Fatalf("credential leaked into log: %s", logText)
	}
	if !strings.Contains(logText, "p=***") {
		t.Fatalf("expected redacted credential in log: %s", logText)
	}
}
