package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	outDir := flag.String("out", "diagnostics/out", "directory for generated IT files, traces, and reports")
	profile := flag.String("encoder-profile", "reference", "IT compressor profile: reference (OpenMPT-style width search) or fixed (minimal one-width control)")
	flag.Parse()
	encoderProfile = *profile

	for _, sub := range []string{"files", "payloads", "traces"} {
		if err := os.MkdirAll(filepath.Join(*outDir, sub), 0o755); err != nil {
			panic(err)
		}
	}

	cv := buildCanonical()
	specs := allSpecs()
	reports := make([]*CaseReport, 0, len(specs))
	for _, spec := range specs {
		fmt.Printf("running %s ...\n", spec.ID)
		report := runCaseSafe(spec, cv, *outDir)
		reports = append(reports, report)
		if report.Panic != "" {
			fmt.Printf("  PANIC: %.200s\n", report.Panic)
		} else if report.Error != "" {
			fmt.Printf("  ERROR: %s\n", report.Error)
		} else if report.Comparison != nil && report.Converter != nil && report.Rate != nil {
			fmt.Printf("  rate=%.3f ratio=%.6f cents=%+.1f maxErr=%.6g mismatchedFrames=%d first=%v\n",
				report.Converter.SampleRateHz,
				report.Rate.Checks[0].RateRatio,
				report.Rate.Checks[0].CentsDeviation,
				report.Comparison.MaxAbsError,
				report.Comparison.MismatchedFrames,
				firstMismatchLabel(report.Comparison.FirstMismatch),
			)
		}
	}

	if err := writeJSON(filepath.Join(*outDir, "reports.json"), reports); err != nil {
		panic(err)
	}
	if err := writeSummaryCSV(filepath.Join(*outDir, "summary.csv"), reports); err != nil {
		panic(err)
	}
	if err := writeSHA256sums(filepath.Join(*outDir, "SHA256SUMS"), reports); err != nil {
		panic(err)
	}
	fmt.Printf("wrote %d cases to %s\n", len(reports), *outDir)
}

func firstMismatchLabel(d *FrameDiff) string {
	if d == nil {
		return "none"
	}
	return fmt.Sprintf("n=%d want=%v got=%v", d.N, d.Want, d.Got)
}

func writeSummaryCSV(path string, reports []*CaseReport) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	header := []string{
		"id", "bit_depth", "frames", "channels", "encoding", "tracker_version",
		"it_file_sha256", "parser_data_len", "payload_len", "parser_prefix_matches",
		"converted_rate_hz", "rate_ratio_vs_c5", "cents_deviation_at_8363_output",
		"internal_length", "internal_channels", "internal_format",
		"max_abs_error", "mismatched_frames", "mismatched_channel_samples", "first_mismatch_n",
		"trace_csv", "error", "panic",
	}
	if err := w.Write(header); err != nil {
		return err
	}
	for _, r := range reports {
		row := []string{
			r.Spec.ID,
			fmt.Sprintf("%d", r.Spec.BitDepth),
			fmt.Sprintf("%d", r.Spec.Frames),
			fmt.Sprintf("%d", r.Spec.Channels),
			string(r.Spec.Encoding),
			fmt.Sprintf("0x%04x", r.Spec.TrackerVersion),
			r.ITFileSHA,
		}
		if r.Parser != nil {
			row = append(row,
				fmt.Sprintf("%d", r.Parser.ParsedDataLength),
				fmt.Sprintf("%d", r.Parser.BuiltPayloadLength),
				fmt.Sprintf("%t", r.Parser.ParsedPrefixMatches),
			)
		} else {
			row = append(row, "", "", "")
		}
		if r.Converter != nil && len(r.Rate.Checks) > 0 {
			row = append(row,
				formatFloat(r.Converter.SampleRateHz),
				formatFloat(r.Rate.Checks[0].RateRatio),
				formatFloat(r.Rate.Checks[0].CentsDeviation),
				fmt.Sprintf("%d", r.Converter.SampleLength),
				fmt.Sprintf("%d", r.Converter.SampleChannels),
				r.Converter.SampleFormat,
			)
		} else {
			row = append(row, "", "", "", "", "", "")
		}
		if r.Comparison != nil {
			firstN := ""
			if r.Comparison.FirstMismatch != nil {
				firstN = fmt.Sprintf("%d", r.Comparison.FirstMismatch.N)
			}
			row = append(row,
				formatFloat(r.Comparison.MaxAbsError),
				fmt.Sprintf("%d", r.Comparison.MismatchedFrames),
				fmt.Sprintf("%d", r.Comparison.MismatchedSamples),
				firstN,
				r.Comparison.TraceCSV,
			)
		} else {
			row = append(row, "", "", "", "", "")
		}
		row = append(row, r.Error, r.Panic)
		if err := w.Write(row); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

func writeSHA256sums(path string, reports []*CaseReport) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	for _, r := range reports {
		if _, err := fmt.Fprintf(f, "%s  %s\n", r.ITFileSHA, filepath.Base(r.ITFile)); err != nil {
			return err
		}
	}
	return nil
}
