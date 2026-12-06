package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	statisticsRequestTimeout  = 20 * time.Second
	statisticsShutdownTimeout = 22 * time.Second
)

type clickHouseStatisticsRow struct {
	Status          string          `json:"status"`
	MaintenanceType string          `json:"maintenance_type"`
	Count           clickHouseCount `json:"count"`
}

type clickHouseCount uint64

func (count *clickHouseCount) UnmarshalJSON(data []byte) error {
	value := string(data)
	if len(data) > 0 && data[0] == '"' {
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
	}
	parsed, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return err
	}
	*count = clickHouseCount(parsed)
	return nil
}

type statisticsRow struct {
	Status          string `json:"status"`
	MaintenanceType string `json:"maintenanceType"`
	Count           uint64 `json:"count"`
}

type statisticsResponse struct {
	Rows  []statisticsRow `json:"rows"`
	Total uint64          `json:"total"`
}

type statisticsError struct {
	Error string `json:"error"`
}

type statisticsHandler struct {
	clickhouse clickhouse
	pgDSN      string
	tokenHash  [sha256.Size]byte
	refreshing atomic.Bool
}

func validateStatisticsListenAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return errors.New("COURSE03_STATS_LISTEN must be a numeric loopback IP and port")
	}
	ip := net.ParseIP(host)
	portNumber, portErr := strconv.Atoi(port)
	if ip == nil || !ip.IsLoopback() || portErr != nil || portNumber < 1 || portNumber > 65535 {
		return errors.New("COURSE03_STATS_LISTEN must be a numeric loopback IP and port")
	}
	return nil
}

func newStatisticsHandler(token string, c clickhouse, pgDSN string) (*statisticsHandler, error) {
	if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
		return nil, errors.New("COURSE03_STATS_TOKEN must contain at least 32 non-whitespace bytes")
	}
	return &statisticsHandler{
		clickhouse: c,
		pgDSN:      pgDSN,
		tokenHash:  sha256.Sum256([]byte(token)),
	}, nil
}

func (h *statisticsHandler) authorized(header string) bool {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" || strings.ContainsAny(token, " \t\r\n") {
		return false
	}
	candidate := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(h.tokenHash[:], candidate[:]) == 1
}

func readStatistics(ctx context.Context, c clickhouse) (statisticsResponse, error) {
	data, err := c.query(ctx, statsJSONQuery, nil)
	if err != nil {
		return statisticsResponse{}, err
	}

	response := statisticsResponse{Rows: make([]statisticsRow, 0)}
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var row clickHouseStatisticsRow
		err := decoder.Decode(&row)
		if errors.Is(err, io.EOF) {
			return response, nil
		}
		if err != nil {
			return statisticsResponse{}, errors.New("invalid ClickHouse statistics response")
		}
		if math.MaxUint64-response.Total < uint64(row.Count) {
			return statisticsResponse{}, errors.New("ClickHouse statistics total overflow")
		}
		response.Total += uint64(row.Count)
		response.Rows = append(response.Rows, statisticsRow{
			Status:          row.Status,
			MaintenanceType: row.MaintenanceType,
			Count:           uint64(row.Count),
		})
	}
}

func (h *statisticsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		if r.ProtoMajor == 1 {
			w.Header().Set("Connection", "close")
		}
		writeStatisticsError(w, http.StatusRequestEntityTooLarge, "request_body_not_allowed")
		return
	}
	if r.URL.Path != "/statistics" {
		writeStatisticsError(w, http.StatusNotFound, "not_found")
		return
	}
	if !h.authorized(r.Header.Get("Authorization")) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeStatisticsError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeStatisticsError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), statisticsRequestTimeout)
	defer cancel()
	if r.Method == http.MethodPost {
		if !h.refreshing.CompareAndSwap(false, true) {
			writeStatisticsError(w, http.StatusConflict, "refresh_in_progress")
			return
		}
		defer h.refreshing.Store(false)
		if _, err := syncSnapshot(ctx, h.clickhouse, h.pgDSN); err != nil {
			writeStatisticsFailure(w, ctx)
			return
		}
	}

	response, err := readStatistics(ctx, h.clickhouse)
	if err != nil {
		writeStatisticsFailure(w, ctx)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		return
	}
}

func writeStatisticsFailure(w http.ResponseWriter, ctx context.Context) {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		writeStatisticsError(w, http.StatusGatewayTimeout, "statistics_timeout")
		return
	}
	writeStatisticsError(w, http.StatusServiceUnavailable, "statistics_unavailable")
}

func writeStatisticsError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(statisticsError{Error: code})
}

func serveStatistics(ctx context.Context, address, token string, c clickhouse, pgDSN string, out io.Writer) error {
	if err := validateStatisticsListenAddress(address); err != nil {
		return err
	}
	handler, err := newStatisticsHandler(token, c, pgDSN)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return errors.New("could not listen on COURSE03_STATS_LISTEN")
	}
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      24 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	if _, err := fmt.Fprintf(out, "serving statistics on %s\n", listener.Addr()); err != nil {
		_ = listener.Close()
		return errors.New("could not report statistics listener address")
	}

	serveResult := make(chan error, 1)
	go func() {
		serveResult <- server.Serve(listener)
	}()
	select {
	case err := <-serveResult:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return errors.New("statistics server stopped unexpectedly")
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), statisticsShutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			<-serveResult
			return errors.New("statistics server shutdown timed out")
		}
		err := <-serveResult
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return errors.New("statistics server stopped unexpectedly")
		}
		return nil
	}
}
