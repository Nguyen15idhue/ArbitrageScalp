package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/analysis"
)

func main() {
	var (
		runs    = flag.String("run", "", "danh sách thư mục run, cách nhau bằng dấu phẩy")
		dataDir = flag.String("data-dir", "./data", "thư mục data")
		out     = flag.String("out", "", "thư mục xuất báo cáo")
	)
	flag.Parse()

	var dirs []string
	if *runs != "" {
		for _, d := range strings.Split(*runs, ",") {
			d = strings.TrimSpace(d)
			if d != "" {
				dirs = append(dirs, d)
			}
		}
	} else {
		latest, err := latestRun(*dataDir)
		if err != nil {
			fail(err.Error())
		}
		dirs = []string{latest}
	}
	for _, d := range dirs {
		if _, err := os.Stat(d); err != nil {
			fail("không thấy run: " + d)
		}
	}

	probes, err := analysis.LoadDirs(dirs)
	if err != nil {
		fail(err.Error())
	}
	s := analysis.Summarize(analysis.SortedRuns(dirs), probes)
	if *out == "" {
		if len(dirs) == 1 {
			*out = filepath.Join("reports", filepath.Base(dirs[0]))
		} else {
			*out = filepath.Join("reports", "aggregate-"+time.Now().Format("20060102-150405"))
		}
	}
	if err := analysis.WriteOutputs(*out, s, probes); err != nil {
		fail(err.Error())
	}

	fmt.Printf("BÁO CÁO PHASE B — %s\n", strings.Join(s.Runs, ", "))
	fmt.Printf("Probe: %d | Filled: %d | Cancelled: %d | Fill rate: %.2f%%\n", s.Count, s.Filled, s.Cancelled, s.FillRate)
	fmt.Println("\nMốc        Mean(bp)   CI95(bp)   n")
	for _, p := range s.Markouts {
		fmt.Printf("%-8d %9.2f %10.2f %4d\n", p.OffsetMS, p.MeanBP, p.CI95, p.N)
	}
	fmt.Printf("\nFill edge: %.2f bp | Adverse@10s: %.2f bp | Toxicity: %.2f bp\n", s.FillEdge, s.Adverse10, s.Toxicity10)
	fmt.Printf("Chi phí: $%.4f (phí $%.4f + trượt $%.4f) | $%.4f/probe | $%.4f/fill | %.2f bp\n",
		s.TotalCostUSDT, s.TotalFeeUSDT, s.TotalSlippageUSDT, s.CostPerProbeUSDT, s.AvgCostPerFillUSDT, s.CostBP)
	fmt.Println("Báo cáo:", *out)
}

func latestRun(dataDir string) (string, error) {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return "", err
	}
	var latest string
	var latestTime time.Time
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(dataDir, e.Name())
		if _, err := os.Stat(filepath.Join(p, "probes.jsonl")); err != nil {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().After(latestTime) {
			latest, latestTime = p, info.ModTime()
		}
	}
	if latest == "" {
		return "", fmt.Errorf("không có run nào trong %s", dataDir)
	}
	return latest, nil
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "LỖI: "+msg)
	os.Exit(2)
}
