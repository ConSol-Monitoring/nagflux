package nagflux

import (
	"encoding/json"
	"math"
	"strconv"

	"github.com/ConSol-Monitoring/nagflux/pkg/collector"
	"github.com/ConSol-Monitoring/nagflux/pkg/helper"
)

// Printable converts from nagfluxfile format to X
type Printable struct {
	collector.Filterable

	Table     string
	Timestamp string
	tags      map[string]string
	fields    map[string]string
}

// PrintForInfluxDB prints the data in influxdb lineformat
func (p *Printable) PrintForInfluxDB(version string) string {
	if helper.VersionOrdinal(version) >= helper.VersionOrdinal("0.9") {
		line := helper.SanitizeInfluxInput(p.Table)
		if len(p.tags) > 0 {
			line += `,` + helper.PrintMapAsString(helper.SanitizeMap(p.tags), ",", "=")
		}
		line += " "
		if len(p.fields) > 0 {
			line += helper.PrintMapAsString(helper.SanitizeMap(p.fields), ",", "=")
		}
		return line + ` ` + helper.SanitizeInfluxInput(p.Timestamp)
	}
	return ""
}

// PrintForElasticsearch prints in the elasticsearch json format
func (p *Printable) PrintForElasticsearch(version, index string) string {
	if helper.VersionOrdinal(version) >= helper.VersionOrdinal("2.0") {
		head := map[string]map[string]string{
			"index": {
				"_index": helper.GenIndex(index, p.Timestamp),
				"_type":  p.Table,
			},
		}
		headJSON, err := json.Marshal(head)
		if err != nil {
			return ""
		}
		data := map[string]any{}
		for key, value := range p.tags {
			data[key] = jsonValue(value)
		}
		for key, value := range p.fields {
			data[key] = jsonValue(value)
		}
		data["timestamp"] = jsonValue(p.Timestamp)
		dataJSON, err := json.Marshal(data)
		if err != nil {
			return ""
		}
		return string(headJSON) + "\n" + string(dataJSON) + "\n"
	}
	return ""
}

func jsonValue(input string) any {
	if _, err := strconv.ParseInt(input, 10, 64); err == nil {
		return json.Number(input)
	}
	if value, err := strconv.ParseFloat(input, 64); err == nil && !math.IsNaN(value) && !math.IsInf(value, 0) {
		return json.Number(input)
	}
	return input
}
