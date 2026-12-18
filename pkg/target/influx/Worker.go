package influx

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/ConSol-Monitoring/nagflux/pkg/collector"
	"github.com/ConSol-Monitoring/nagflux/pkg/collector/nagflux"
	"github.com/ConSol-Monitoring/nagflux/pkg/data"
	"github.com/ConSol-Monitoring/nagflux/pkg/helper"
	"github.com/ConSol-Monitoring/nagflux/pkg/logging"
	"github.com/ConSol-Monitoring/nagflux/pkg/statistics"
	"github.com/kdar/factorlog"
)

// Worker reads data from the queue and sends them to the influxdb.
type Worker struct {
	workerID              int
	quit                  chan bool
	quitInternal          chan bool
	jobs                  chan collector.Printable
	connection            string
	dumpFile              string
	log                   *factorlog.FactorLog
	version               string
	connector             *Connector
	httpClient            http.Client
	IsRunning             bool
	promServer            statistics.PrometheusServer
	target                data.Target
	stopReadingDataIfDown bool
}

const dataTimeout = time.Duration(5) * time.Second

var (
	errorInterrupted  = errors.New("got interrupted")
	errorBadRequest   = errors.New("400 Bad Request")
	errorHTTPClient   = errors.New("http Client got an error")
	errorFailedToSend = errors.New("could not send data")
	error500          = errors.New("error 500")
)

var mutex = &sync.Mutex{}

// WorkerGenerator generates a new Worker and starts it.
func WorkerGenerator(jobs chan collector.Printable, connection, dumpFile, version string,
	connector *Connector, target data.Target, stopReadingDataIfDown bool,
) func(workerId int) *Worker {
	return func(workerId int) *Worker {
		// timeout := time.Duration(5 * time.Second)
		timeout := connector.httpClient.Timeout
		transport := &http.Transport{
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true,
			},
		}
		client := http.Client{Timeout: timeout, Transport: transport}
		worker := &Worker{
			workerID: workerId, quit: make(chan bool),
			quitInternal: make(chan bool, 1), jobs: jobs,
			connection: connection, dumpFile: nagflux.GenDumpfileName(dumpFile, target),
			log: logging.GetLogger(), version: version,
			connector: connector, httpClient: client, IsRunning: true, promServer: statistics.GetPrometheusServer(),
			target: target, stopReadingDataIfDown: stopReadingDataIfDown,
		}
		go worker.run()
		return worker
	}
}

// Stop stops the worker
func (worker *Worker) Stop() {
	worker.quitInternal <- true
	worker.quit <- true
	<-worker.quit
	worker.IsRunning = false
	worker.log.Debug("InfluxWorker(" + worker.target.Name + ") stopped")
}

// Tries to send data all the time.
func (worker *Worker) run() {
	var queries []collector.Printable
	var query collector.Printable
	for {
		testConnector := false
		switch {
		case worker.stopReadingDataIfDown && !worker.connector.IsAlive():
			testConnector = true
			fallthrough
		case worker.stopReadingDataIfDown && !worker.connector.DatabaseExists():
			// wait for quit or test connector / database every 10 seconds
			select {
			case <-worker.quit:
				worker.log.Debug("InfluxWorker(" + worker.target.Name + ") quitting...")
				worker.quit <- true
				return
			case <-time.After(time.Duration(10) * time.Second):
				if testConnector {
					// Test Influxdb
					test := worker.connector.TestIfIsAlive(worker.stopReadingDataIfDown)
					worker.log.Trace("Retry TestIfIsAlive InfluxWorker(" + worker.target.Name + "): " + strconv.FormatBool(test))
				} else {
					// Test Database
					test := worker.connector.TestDatabaseExists()
					worker.log.Trace("Retry TestDatabaseExists InfluxWorker(" + worker.target.Name + "): " + strconv.FormatBool(test))
				}
			}

		default:
			// wait for quit or incoming jobs
			select {
			case <-worker.quit:
				worker.log.Debug("InfluxWorker(" + worker.target.Name + ") quitting...")
				worker.sendBuffer(queries)
				worker.quit <- true
				return
			case query = <-worker.jobs:
				test := query.TestTargetFilter(worker.target.Name)
				worker.log.Trace("TestTargetFilter (" + worker.target.Name + "): " + strconv.FormatBool(test))
				if test {
					queries = append(queries, query)
					if len(queries) == 500 {
						worker.sendBuffer(queries)
						queries = queries[:0]
					}
				}
			case <-time.After(dataTimeout):
				worker.sendBuffer(queries)
				queries = queries[:0]
			}
		}
	}
}

// Sends the given queries to the influxdb.
func (worker *Worker) sendBuffer(queries []collector.Printable) {
	if len(queries) == 0 {
		return
	}

	var lineQueries []string
	for _, query := range queries {
		cast := worker.castJobToString(query)
		lineQueries = append(lineQueries, cast)
	}

	var dataToSend []byte
	for _, lineQuery := range lineQueries {
		dataToSend = append(dataToSend, []byte(lineQuery)...)
	}

	startTime := time.Now()
	sendErr := worker.sendData(dataToSend, true)
	if sendErr != nil {
		worker.connector.TestIfIsAlive(worker.stopReadingDataIfDown)
		worker.connector.TestDatabaseExists()
		for range 2 {
			switch sendErr {
			case errorBadRequest:
				// Maybe just a few queries are wrong, so send them one by one and find the bad one
				var badQueries []string
				for _, lineQuery := range lineQueries {
					queryErr := worker.sendData([]byte(lineQuery), false)
					if queryErr != nil {
						badQueries = append(badQueries, lineQuery)
					}
				}
				worker.dumpErrorQueries("\n\nOne of the values is not clean..\n", badQueries)
				sendErr = nil
			case nil:
				// Single point of exit
				break
			default:
				if err := worker.waitForQuitOrGoOn(); err != nil {
					// No error handling, because it's time to terminate
					worker.dumpRemainingQueries(lineQueries)
				}
				// Resend Data
				sendErr = worker.sendData(dataToSend, false)
			}
		}
		if sendErr != nil {
			// if there is still an error dump the queries and go on
			worker.log.Infof("Dumping queries which couldn't be sent to: %s", worker.dumpFile)
			worker.dumpQueries(worker.dumpFile, lineQueries)
		}
	}
	worker.promServer.BytesSend.WithLabelValues("InfluxDB").Add(float64(len(lineQueries)))
	timeDiff := float64(time.Since(startTime).Seconds() * 1000)
	if timeDiff >= 0 {
		worker.promServer.SendDuration.WithLabelValues("InfluxDB").Add(timeDiff)
	}
}

// Reads the queries from the global queue and returns them as string.
func (worker *Worker) readQueriesFromQueue() []string {
	var queries []string
	var query collector.Printable
	stop := false
	for !stop {
		select {
		case query = <-worker.jobs:
			if query.TestTargetFilter(worker.target.Name) {
				cast := worker.castJobToString(query)
				queries = append(queries, cast)
			}
		case <-time.After(time.Duration(200) * time.Millisecond):
			stop = true
		}
	}
	return queries
}

// sends the raw data to influxdb and returns an err if given.
func (worker *Worker) sendData(rawData []byte, log bool) error {
	if log {
		worker.log.Debug("sendData (" + worker.target.Name + ")\n" + string(rawData))
	}
	req, err := http.NewRequest(http.MethodPost, worker.connection, bytes.NewBuffer(rawData))
	if err != nil {
		worker.log.Warnf("sendData request error: %s", helper.RedactURLCredentials(err.Error()))
		return errorHTTPClient
	}
	req.Header.Set("User-Agent", "Nagflux")
	if worker.version == "2.0" {
		req.Header.Set("Authorization", "Token "+worker.connector.authToken)
	}
	resp, err := worker.httpClient.Do(req)
	if err != nil {
		worker.log.Warnf("sendData transport error: %s", helper.RedactURLCredentials(err.Error()))
		return errorHTTPClient
	}
	defer resp.Body.Close()
	worker.log.Debug(resp.Status)
	if resp.StatusCode >= http.StatusOK && resp.StatusCode < 300 {
		// OK
		return nil
	} else if resp.StatusCode == http.StatusInternalServerError {
		// Temporarily timeout
		if log {
			worker.logHTTPResponse(resp)
		}
		return error500
	} else if resp.StatusCode == http.StatusBadRequest {
		// Bad Request
		if log {
			worker.logHTTPResponse(resp)
		}
		return errorBadRequest
	}
	// HTTP Error
	if log {
		worker.logHTTPResponse(resp)
	}
	return errorFailedToSend
}

// Logs a http response to warn.
func (worker *Worker) logHTTPResponse(resp *http.Response) {
	body, _ := io.ReadAll(resp.Body)
	worker.log.Warnf("Influx status: %s - %s", resp.Status, string(body))
}

// Waits on an internal quit signal.
func (worker *Worker) waitForQuitOrGoOn() error {
	select {
	// Got stop signal
	case <-worker.quitInternal:
		worker.log.Debug("Received quit")
		worker.quitInternal <- true
		return errorInterrupted
	// Timeout and retry
	case <-time.After(time.Duration(10) * time.Second):
		return nil
	}
}

// Writes the bad queries to a dumpfile.
func (worker *Worker) dumpErrorQueries(messageForLog string, errorQueries []string) {
	errorFile := worker.dumpFile + "-errors"
	worker.log.Warnf("Dumping queries with errors to: %s", errorFile)
	errorQueries = append([]string{messageForLog}, errorQueries...)
	worker.dumpQueries(errorFile, errorQueries)
}

// Dumps the remaining queries if a quit signal arises.
func (worker *Worker) dumpRemainingQueries(remainingQueries []string) {
	worker.log.Debugf("Global queue %d own queue %d", len(worker.jobs), len(remainingQueries))
	if len(worker.jobs) != 0 || len(remainingQueries) != 0 {
		worker.log.Debug("Saving queries to disk")
		remainingQueries = append(remainingQueries, worker.readQueriesFromQueue()...)
		worker.log.Debugf("dumping %d queries", len(remainingQueries))
		worker.dumpQueries(worker.dumpFile, remainingQueries)
	}
}

// Writes queries to a dumpfile.
func (worker *Worker) dumpQueries(filename string, queries []string) {
	mutex.Lock()
	if _, err := os.Stat(filename); os.IsNotExist(err) {
		if _, err := os.Create(filename); err != nil {
			worker.log.Critical(err)
		}
	}
	if f, err := os.OpenFile(filename, os.O_APPEND|os.O_WRONLY, 0o600); err != nil {
		worker.log.Critical(err)
	} else {
		defer f.Close()
		for _, query := range queries {
			if _, err = f.WriteString(query); err != nil {
				worker.log.Critical(err)
			}
		}
	}
	mutex.Unlock()
}

// Converts an collector.Printable to a string. Can exit the program if Influx version is not supported
func (worker *Worker) castJobToString(job collector.Printable) string {
	var result string
	// var err error

	if helper.VersionOrdinal(worker.version) >= helper.VersionOrdinal("0.9") {
		result = job.PrintForInfluxDB(worker.version)
	} else {
		worker.log.Fatalf("This influxversion [%s] given in the config is not supported", worker.version)
		// err = errors.New("This influxversion given in the config is not supported")
	}

	if len(result) > 1 && result[len(result)-1:] != "\n" {
		result += "\n"
	}
	// return result, err
	return result
}
