// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package reports

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/strutil"
)

// FormatResultJSON serializes a ReportResult to a JSON string.
func FormatResultJSON(res ReportResult, indent bool) (string, error) {
	var bytes []byte
	var err error
	if indent {
		bytes, err = json.MarshalIndent(res, "", "  ")
	} else {
		bytes, err = json.Marshal(res)
	}
	if err != nil {
		return "", fmt.Errorf("failed to marshal report result to json: %w", err)
	}
	return string(bytes), nil
}

// FormatResultTable renders a ReportResult as a structured tabular text string.
func FormatResultTable(res ReportResult) (string, error) {
	var sb strings.Builder
	fmt.Fprintf(&sb, "=== REPORT: %s ===\n", strings.ToUpper(string(res.ReportType)))
	header := []strutil.KeyValue{
		{Key: "Status", Value: res.Status},
		{Key: "Message", Value: res.Message},
		{Key: "Timestamp", Value: res.Timestamp.Format(time.RFC3339)},
	}
	if res.Metadata.Environment != "" {
		header = append(header, strutil.KeyValue{Key: "Env", Value: res.Metadata.Environment})
	}
	sb.WriteString(strutil.KeyValueBlock{
		Pairs:     header,
		KeySuffix: ":",
		Separator: strutil.NarrowColumnSeparator,
		KeyWidth:  resultHeaderKeyWidth,
	}.String())
	sb.WriteString("--- METRICS ---\n")

	keys := make([]string, 0, len(res.Data))
	for k := range res.Data {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	metrics := make([]strutil.KeyValue, 0, len(keys))
	for _, k := range keys {
		metrics = append(metrics, strutil.KeyValue{Key: k, Value: fmt.Sprint(res.Data[k])})
	}
	sb.WriteString(strutil.KeyValueBlock{
		Pairs:     metrics,
		Separator: ": ",
		KeyWidth:  resultMetricKeyWidth,
	}.String())

	return sb.String(), nil
}

const (
	resultHeaderKeyWidth = 10
	resultMetricKeyWidth = 22
)

// FormatResultMap returns a map projection of the ReportResult envelope.
func FormatResultMap(res ReportResult) map[string]any {
	return res.ToMap()
}

// FormatResultText renders a concise human-readable text representation of the report.
func FormatResultText(res ReportResult) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "[%s] %s: %s", strings.ToUpper(res.Status), res.ReportType, res.Message)
	if len(res.Data) > 0 {
		keys := make([]string, 0, len(res.Data))
		for k := range res.Data {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		sb.WriteString(" (")
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%v", k, res.Data[k]))
		}
		sb.WriteString(strings.Join(parts, ", "))
		sb.WriteString(")")
	}
	return sb.String()
}

// FormatReport routes a ReportResult to the desired format presentation.
func FormatReport(format ReportFormat, res ReportResult) (any, error) {
	switch format {
	case FormatJSON:
		return FormatResultJSON(res, true)
	case FormatTable:
		return FormatResultTable(res)
	case FormatText:
		return FormatResultText(res), nil
	case FormatMap, "":
		return FormatResultMap(res), nil
	default:
		return nil, fmt.Errorf("unsupported report format %q", format)
	}
}
