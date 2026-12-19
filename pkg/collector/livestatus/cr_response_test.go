package livestatus

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/ConSol-Monitoring/nagflux/pkg/logging"
)

// newLivestatusStub starts a loopback livestatus server that answers each query with the configured response.
// A missing response behaves like an empty livestatus result.
func newLivestatusStub(t *testing.T, answers map[string]string) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = listener.Close()
	})
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				reader := bufio.NewReader(conn)
				var query strings.Builder
				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					query.WriteString(line)
					if line == "\n" {
						break
					}
				}
				answer, found := answers[query.String()]
				if !found {
					answer = "\n\n"
				}
				_, _ = conn.Write([]byte(answer))
			}(conn)
		}
	}()
	return listener.Addr().String()
}

func TestConnectToLivestatusDoesNotForwardCRResponse(t *testing.T) {
	logging.InitTestLogger()
	address := newLivestatusStub(t, map[string]string{"test\n\n": "\r"})
	connector := &Connector{
		Log:               logging.GetLogger(),
		LivestatusAddress: address,
		ConnectionType:    "tcp",
	}
	records := make(chan []string)
	finished := make(chan bool, 1)
	go connector.connectToLivestatus("test\n\n", records, finished)

	select {
	case record := <-records:
		t.Fatalf("unexpected record delivered for CR response: %#v", record)
	case result := <-finished:
		if !result {
			t.Fatal("connector reported a failed connection")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("connector timed out")
	}
}

func TestHandleQueryForNotificationsEmptyRecord(t *testing.T) {
	logging.InitTestLogger()
	collector := &Collector{log: logging.GetLogger()}
	if result := collector.handleQueryForNotifications(nil); result != nil {
		t.Fatalf("expected nil for empty record, got %#v", result)
	}
	if result := collector.handleQueryForNotifications([]string{}); result != nil {
		t.Fatalf("expected nil for empty record, got %#v", result)
	}
}

func TestCacheBuilderIgnoresCRResponse(t *testing.T) {
	logging.InitTestLogger()
	address := newLivestatusStub(t, map[string]string{
		QueryForDowntimeid:         "1;0;1\n",
		QueryForHostsInDowntime:    "\r",
		QueryForServicesInDowntime: "\r",
	})
	connector := &Connector{
		Log:               logging.GetLogger(),
		LivestatusAddress: address,
		ConnectionType:    "tcp",
	}
	builder := &CacheBuilder{
		livestatusConnector: connector,
		log:                 logging.GetLogger(),
	}
	cache := builder.createLivestatusCache()
	if len(cache.downtime) != 0 {
		t.Fatalf("expected empty downtime cache, got %#v", cache.downtime)
	}
}
