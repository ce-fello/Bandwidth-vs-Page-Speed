package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
)

type speedRow struct {
	Run          int     `json:"run"`
	URL          string  `json:"url"`
	Bytes        int64   `json:"bytes"`
	Seconds      float64 `json:"seconds"`
	Mbps         float64 `json:"mbps"`
	StartedAtUTC string  `json:"started_at_utc"`
	Error        string  `json:"error,omitempty"`
}

type pageRow struct {
	Site           string   `json:"site"`
	URL            string   `json:"url"`
	Split          string   `json:"split"`
	Run            int      `json:"run"`
	StartedAtUTC   string   `json:"started_at_utc"`
	BytesEncoded   int64    `json:"bytes_encoded"`
	Seconds        float64  `json:"seconds"`
	Requests       int      `json:"requests"`
	Origins        []string `json:"origins"`
	OriginCount    int      `json:"origin_count"`
	FailedRequests int      `json:"failed_requests"`
	Error          string   `json:"error,omitempty"`
}

type stats struct {
	N        int     `json:"n"`
	Mean     float64 `json:"mean"`
	SD       float64 `json:"sd"`
	CI95Low  float64 `json:"ci95_low"`
	CI95High float64 `json:"ci95_high"`
	CI95Half float64 `json:"ci95_half"`
}

type siteSummary struct {
	Site                    string  `json:"site"`
	URL                     string  `json:"url"`
	Split                   string  `json:"split"`
	Runs                    int     `json:"runs"`
	Seconds                 stats   `json:"seconds"`
	BytesEncoded            stats   `json:"bytes_encoded"`
	Requests                stats   `json:"requests"`
	OriginCount             stats   `json:"origin_count"`
	SecondsMean             float64 `json:"seconds_mean"`
	BytesMean               float64 `json:"bytes_mean"`
	RequestsMean            float64 `json:"requests_mean"`
	OriginCountMean         float64 `json:"origin_count_mean"`
	SiteThroughputMbps      float64 `json:"site_throughput_mbps"`
	SOverCSeconds           float64 `json:"s_over_c_seconds"`
	CToSiteRatio            float64 `json:"c_to_site_ratio"`
	ModelPredSeconds        float64 `json:"model_pred_seconds,omitempty"`
	BaselinePredSeconds     float64 `json:"baseline_pred_seconds,omitempty"`
	ModelAbsErrorSeconds    float64 `json:"model_abs_error_seconds,omitempty"`
	BaselineAbsErrorSeconds float64 `json:"baseline_abs_error_seconds,omitempty"`
}

type speedRunTableRow struct {
	Run     int     `json:"run"`
	BytesMB float64 `json:"bytes_mb"`
	Seconds float64 `json:"seconds"`
	Mbps    float64 `json:"mbps"`
}

type targetRunTableRow struct {
	Run         int     `json:"run"`
	BytesMB     float64 `json:"bytes_mb"`
	Seconds     float64 `json:"seconds"`
	Requests    int     `json:"requests"`
	OriginCount int     `json:"origin_count"`
}

type testErrorRow struct {
	Site                    string  `json:"site"`
	SecondsMean             float64 `json:"seconds_mean"`
	BaselinePredSeconds     float64 `json:"baseline_pred_seconds"`
	ModelPredSeconds        float64 `json:"model_pred_seconds"`
	ModelAbsErrorSeconds    float64 `json:"model_abs_error_seconds"`
	BaselineAbsErrorSeconds float64 `json:"baseline_abs_error_seconds"`
}

type diffCI struct {
	Diff     float64 `json:"diff"`
	DF       float64 `json:"df"`
	CI95Low  float64 `json:"ci95_low"`
	CI95High float64 `json:"ci95_high"`
	CI95Half float64 `json:"ci95_half"`
}

type metrics struct {
	MAE          float64 `json:"mae"`
	RMSE         float64 `json:"rmse"`
	MAPE         float64 `json:"mape"`
	BaselineMAE  float64 `json:"baseline_mae"`
	BaselineRMSE float64 `json:"baseline_rmse"`
}

type modelSummary struct {
	Coefficients map[string]float64 `json:"coefficients"`
	TrainMetrics metrics            `json:"train_metrics"`
	TestMetrics  metrics            `json:"test_metrics"`
}

type summary struct {
	SpeedRows               []speedRow          `json:"speed_rows"`
	PageRows                []pageRow           `json:"page_rows"`
	SpeedRunsTable          []speedRunTableRow  `json:"speed_runs_table"`
	TargetRunsTable         []targetRunTableRow `json:"target_runs_table"`
	TestErrorTable          []testErrorRow      `json:"test_error_table"`
	SpeedMbps               stats               `json:"speed_mbps"`
	TargetSite              siteSummary         `json:"target_site"`
	TargetRatesMbps         stats               `json:"target_rates_mbps"`
	WelchCMinusSiteRateMbps diffCI              `json:"welch_c_minus_site_rate_mbps"`
	Sites                   []siteSummary       `json:"sites"`
	Model                   modelSummary        `json:"model"`
}

func main() {
	speedPath := flag.String("speed", "", "speed JSONL")
	pagesPath := flag.String("pages", "", "page JSONL")
	outPath := flag.String("out", "artifacts/processed/summary.json", "summary JSON")
	flag.Parse()
	if *speedPath == "" || *pagesPath == "" {
		fmt.Fprintln(os.Stderr, "provide -speed and -pages")
		os.Exit(2)
	}

	speedRows, err := readJSONL[speedRow](*speedPath)
	must(err)
	pageRows, err := readJSONL[pageRow](*pagesPath)
	must(err)

	speedRows = filterSpeed(speedRows)
	pageRows = filterPages(pageRows)
	if len(speedRows) < 2 {
		die("need at least two successful speed measurements")
	}
	if len(pageRows) == 0 {
		die("need successful page measurements")
	}

	speedValues := make([]float64, 0, len(speedRows))
	speedRunsTable := make([]speedRunTableRow, 0, len(speedRows))
	for _, row := range speedRows {
		speedValues = append(speedValues, row.Mbps)
		speedRunsTable = append(speedRunsTable, speedRunTableRow{
			Run:     row.Run,
			BytesMB: float64(row.Bytes) / 1_000_000,
			Seconds: row.Seconds,
			Mbps:    row.Mbps,
		})
	}
	cStats := summarize(speedValues)
	cBytesPerSecond := cStats.Mean * 1_000_000 / 8

	bySite := map[string][]pageRow{}
	for _, row := range pageRows {
		bySite[row.Site] = append(bySite[row.Site], row)
	}
	names := make([]string, 0, len(bySite))
	for name := range bySite {
		names = append(names, name)
	}
	sort.Strings(names)

	sites := make([]siteSummary, 0, len(names))
	for _, name := range names {
		rows := bySite[name]
		seconds := make([]float64, 0, len(rows))
		bytesEncoded := make([]float64, 0, len(rows))
		requests := make([]float64, 0, len(rows))
		origins := make([]float64, 0, len(rows))
		for _, row := range rows {
			seconds = append(seconds, row.Seconds)
			bytesEncoded = append(bytesEncoded, float64(row.BytesEncoded))
			requests = append(requests, float64(row.Requests))
			origins = append(origins, float64(row.OriginCount))
		}
		sMean := mean(bytesEncoded)
		tMean := mean(seconds)
		throughput := sMean * 8 / tMean / 1_000_000
		sites = append(sites, siteSummary{
			Site:               name,
			URL:                rows[0].URL,
			Split:              rows[0].Split,
			Runs:               len(rows),
			Seconds:            summarize(seconds),
			BytesEncoded:       summarize(bytesEncoded),
			Requests:           summarize(requests),
			OriginCount:        summarize(origins),
			SecondsMean:        tMean,
			BytesMean:          sMean,
			RequestsMean:       mean(requests),
			OriginCountMean:    mean(origins),
			SiteThroughputMbps: throughput,
			SOverCSeconds:      sMean / cBytesPerSecond,
			CToSiteRatio:       cStats.Mean / throughput,
		})
	}

	target := sites[0]
	if idx := siteIndex(sites, "dfki"); idx >= 0 {
		target = sites[idx]
	}
	targetRates := make([]float64, 0, len(bySite[target.Site]))
	targetRunsTable := make([]targetRunTableRow, 0, len(bySite[target.Site]))
	for _, row := range bySite[target.Site] {
		targetRates = append(targetRates, float64(row.BytesEncoded)*8/row.Seconds/1_000_000)
		targetRunsTable = append(targetRunsTable, targetRunTableRow{
			Run:         row.Run,
			BytesMB:     float64(row.BytesEncoded) / 1_000_000,
			Seconds:     row.Seconds,
			Requests:    row.Requests,
			OriginCount: row.OriginCount,
		})
	}

	train := pickBySplit(sites, "train")
	test := pickBySplit(sites, "test")
	model := modelSummary{}
	testErrorTable := make([]testErrorRow, 0, len(test))
	if len(train) >= 4 && len(test) > 0 {
		beta, err := fitOLS(train)
		must(err)
		model.Coefficients = map[string]float64{
			"alpha_seconds":   beta[0],
			"s_over_c_weight": beta[1],
			"request_seconds": beta[2],
			"origin_seconds":  beta[3],
		}
		model.TrainMetrics = applyMetrics(sites, train, beta)
		model.TestMetrics = applyMetrics(sites, test, beta)
		for i := range sites {
			pred := predict(beta, sites[i])
			sites[i].ModelPredSeconds = pred
			sites[i].BaselinePredSeconds = sites[i].SOverCSeconds
			sites[i].ModelAbsErrorSeconds = math.Abs(pred - sites[i].SecondsMean)
			sites[i].BaselineAbsErrorSeconds = math.Abs(sites[i].SOverCSeconds - sites[i].SecondsMean)
			if sites[i].Site == target.Site {
				target = sites[i]
			}
		}
		for _, site := range sites {
			if site.Split != "test" {
				continue
			}
			testErrorTable = append(testErrorTable, testErrorRow{
				Site:                    site.Site,
				SecondsMean:             site.SecondsMean,
				BaselinePredSeconds:     site.BaselinePredSeconds,
				ModelPredSeconds:        site.ModelPredSeconds,
				ModelAbsErrorSeconds:    site.ModelAbsErrorSeconds,
				BaselineAbsErrorSeconds: site.BaselineAbsErrorSeconds,
			})
		}
	}

	out := summary{
		SpeedRows:               speedRows,
		PageRows:                pageRows,
		SpeedRunsTable:          speedRunsTable,
		TargetRunsTable:         targetRunsTable,
		TestErrorTable:          testErrorTable,
		SpeedMbps:               cStats,
		TargetSite:              target,
		TargetRatesMbps:         summarize(targetRates),
		WelchCMinusSiteRateMbps: welchCI(speedValues, targetRates),
		Sites:                   sites,
		Model:                   model,
	}
	must(os.MkdirAll(filepath.Dir(*outPath), 0o755))
	f, err := os.Create(*outPath)
	must(err)
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	must(enc.Encode(out))
	fmt.Println("wrote", *outPath)
}

func readJSONL[T any](path string) ([]T, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var rows []T
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var row T
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, scanner.Err()
}

func filterSpeed(rows []speedRow) []speedRow {
	out := rows[:0]
	for _, row := range rows {
		if row.Error == "" && row.Mbps > 0 {
			out = append(out, row)
		}
	}
	return out
}

func filterPages(rows []pageRow) []pageRow {
	out := rows[:0]
	for _, row := range rows {
		if row.Error == "" && row.BytesEncoded > 0 && row.Seconds > 0 {
			out = append(out, row)
		}
	}
	return out
}

func summarize(xs []float64) stats {
	n := len(xs)
	avg := mean(xs)
	sd := sampleSD(xs)
	half := 0.0
	if n > 1 {
		half = tcrit95(float64(n-1)) * sd / math.Sqrt(float64(n))
	}
	return stats{N: n, Mean: avg, SD: sd, CI95Low: avg - half, CI95High: avg + half, CI95Half: half}
}

func mean(xs []float64) float64 {
	sum := 0.0
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}

func sampleSD(xs []float64) float64 {
	if len(xs) < 2 {
		return 0
	}
	avg := mean(xs)
	sum := 0.0
	for _, x := range xs {
		d := x - avg
		sum += d * d
	}
	return math.Sqrt(sum / float64(len(xs)-1))
}

func tcrit95(df float64) float64 {
	table := []struct {
		df float64
		t  float64
	}{
		{1, 12.706}, {2, 4.303}, {3, 3.182}, {4, 2.776}, {5, 2.571},
		{6, 2.447}, {7, 2.365}, {8, 2.306}, {9, 2.262}, {10, 2.228},
		{11, 2.201}, {12, 2.179}, {13, 2.160}, {14, 2.145}, {15, 2.131},
		{16, 2.120}, {17, 2.110}, {18, 2.101}, {19, 2.093}, {20, 2.086},
		{25, 2.060}, {30, 2.042}, {40, 2.021}, {60, 2.000}, {120, 1.980},
	}
	for _, row := range table {
		if df <= row.df {
			return row.t
		}
	}
	return 1.96
}

func welchCI(a, b []float64) diffCI {
	ma, mb := mean(a), mean(b)
	va, vb := sampleSD(a)*sampleSD(a), sampleSD(b)*sampleSD(b)
	na, nb := float64(len(a)), float64(len(b))
	se2 := va/na + vb/nb
	se := math.Sqrt(se2)
	df := na + nb - 2
	if se > 0 {
		den := 0.0
		if na > 1 {
			den += math.Pow(va/na, 2) / (na - 1)
		}
		if nb > 1 {
			den += math.Pow(vb/nb, 2) / (nb - 1)
		}
		if den > 0 {
			df = se2 * se2 / den
		}
	}
	diff := ma - mb
	half := tcrit95(df) * se
	return diffCI{Diff: diff, DF: df, CI95Low: diff - half, CI95High: diff + half, CI95Half: half}
}

func fitOLS(rows []siteSummary) ([]float64, error) {
	xtx := make([][]float64, 4)
	for i := range xtx {
		xtx[i] = make([]float64, 4)
	}
	xty := make([]float64, 4)
	for _, row := range rows {
		x := []float64{1, row.SOverCSeconds, row.RequestsMean, row.OriginCountMean}
		for i := range x {
			xty[i] += x[i] * row.SecondsMean
			for j := range x {
				xtx[i][j] += x[i] * x[j]
			}
		}
	}
	return solveLinear(xtx, xty)
}

func solveLinear(a [][]float64, b []float64) ([]float64, error) {
	n := len(b)
	aug := make([][]float64, n)
	for i := range aug {
		aug[i] = append(append([]float64{}, a[i]...), b[i])
	}
	for col := 0; col < n; col++ {
		pivot := col
		for r := col + 1; r < n; r++ {
			if math.Abs(aug[r][col]) > math.Abs(aug[pivot][col]) {
				pivot = r
			}
		}
		if math.Abs(aug[pivot][col]) < 1e-12 {
			return nil, fmt.Errorf("singular matrix")
		}
		aug[col], aug[pivot] = aug[pivot], aug[col]
		div := aug[col][col]
		for j := col; j <= n; j++ {
			aug[col][j] /= div
		}
		for r := 0; r < n; r++ {
			if r == col {
				continue
			}
			f := aug[r][col]
			for j := col; j <= n; j++ {
				aug[r][j] -= f * aug[col][j]
			}
		}
	}
	out := make([]float64, n)
	for i := range out {
		out[i] = aug[i][n]
	}
	return out, nil
}

func predict(beta []float64, row siteSummary) float64 {
	return beta[0] + beta[1]*row.SOverCSeconds + beta[2]*row.RequestsMean + beta[3]*row.OriginCountMean
}

func applyMetrics(all []siteSummary, rows []siteSummary, beta []float64) metrics {
	errs := make([]float64, 0, len(rows))
	rel := make([]float64, 0, len(rows))
	base := make([]float64, 0, len(rows))
	for _, row := range rows {
		pred := predict(beta, row)
		err := pred - row.SecondsMean
		errs = append(errs, err)
		rel = append(rel, math.Abs(err)/row.SecondsMean)
		base = append(base, row.SOverCSeconds-row.SecondsMean)
	}
	return metrics{MAE: meanAbs(errs), RMSE: rmse(errs), MAPE: mean(rel) * 100, BaselineMAE: meanAbs(base), BaselineRMSE: rmse(base)}
}

func meanAbs(xs []float64) float64 {
	sum := 0.0
	for _, x := range xs {
		sum += math.Abs(x)
	}
	return sum / float64(len(xs))
}

func rmse(xs []float64) float64 {
	sum := 0.0
	for _, x := range xs {
		sum += x * x
	}
	return math.Sqrt(sum / float64(len(xs)))
}

func pickBySplit(sites []siteSummary, split string) []siteSummary {
	var out []siteSummary
	for _, site := range sites {
		if site.Split == split {
			out = append(out, site)
		}
	}
	return out
}

func siteIndex(sites []siteSummary, name string) int {
	for i, site := range sites {
		if site.Site == name {
			return i
		}
	}
	return -1
}

func must(err error) {
	if err != nil {
		die(err.Error())
	}
}

func die(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(1)
}
