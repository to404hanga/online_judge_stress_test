package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/spf13/pflag"
)

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type loginResponse struct {
	Message string `json:"message"`
	Error   string `json:"error"`
}

type startCompetitionRequest struct {
	CompetitionID int `json:"competition_id"`
}

type ojAPIResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type userSession struct {
	Username               string
	BearerToken            string
	CompetitionJWTToken    string
	LoginError             error
	StartCompetitionError  error
	StartCompetitionResult *ojAPIResponse
}

func normalizeBearerToken(token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(token), "bearer ") {
		return token
	}
	return "Bearer " + token
}

func getHeaderOrCookieToken(resp *http.Response, headerKey, cookieName string) string {
	if v := strings.TrimSpace(resp.Header.Get(headerKey)); v != "" {
		return v
	}
	for _, c := range resp.Cookies() {
		if strings.EqualFold(c.Name, cookieName) {
			return strings.TrimSpace(c.Value)
		}
	}
	return ""
}

func login(ctx context.Context, httpClient *http.Client, baseURL, username, password string) (string, *loginResponse, error) {
	u := strings.TrimRight(baseURL, "/") + "/auth/login"
	bodyBytes, err := json.Marshal(loginRequest{Username: username, Password: password})
	if err != nil {
		return "", nil, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", nil, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", nil, fmt.Errorf("http %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var lr loginResponse
	if err := json.Unmarshal(respBody, &lr); err != nil {
		return "", nil, fmt.Errorf("decode response: %w (raw=%s)", err, strings.TrimSpace(string(respBody)))
	}

	token := getHeaderOrCookieToken(resp, "X-JWT-Token", "X-JWT-Token")
	token = normalizeBearerToken(token)
	if token == "" {
		if lr.Error != "" {
			return "", &lr, errors.New(lr.Error)
		}
		return "", &lr, errors.New("missing X-JWT-Token in login response")
	}
	if lr.Error != "" {
		return "", &lr, errors.New(lr.Error)
	}
	return token, &lr, nil
}

func startCompetition(ctx context.Context, httpClient *http.Client, baseURL, bearerToken string, competitionID int) (string, *ojAPIResponse, error) {
	u, err := url.Parse(strings.TrimRight(baseURL, "/") + "/api/online-judge-controller")
	if err != nil {
		return "", nil, fmt.Errorf("parse base url: %w", err)
	}
	q := u.Query()
	q.Set("cmd", "StartCompetition")
	u.RawQuery = q.Encode()

	bodyBytes, err := json.Marshal(startCompetitionRequest{CompetitionID: competitionID})
	if err != nil {
		return "", nil, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(bodyBytes))
	if err != nil {
		return "", nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", normalizeBearerToken(bearerToken))

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", nil, fmt.Errorf("http %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var apiResp ojAPIResponse
	if err := json.Unmarshal(respBody, &apiResp); err != nil {
		return "", nil, fmt.Errorf("decode response: %w (raw=%s)", err, strings.TrimSpace(string(respBody)))
	}
	if apiResp.Code != 0 {
		return "", &apiResp, fmt.Errorf("code=%d message=%s", apiResp.Code, apiResp.Message)
	}

	competitionToken := getHeaderOrCookieToken(resp, "X-Competition-JWT-Token", "X-Competition-JWT-Token")
	competitionToken = strings.TrimSpace(competitionToken)
	if competitionToken == "" {
		return "", &apiResp, errors.New("missing X-Competition-JWT-Token in response")
	}
	return competitionToken, &apiResp, nil
}

func parseStartTime(startAt string, startAfter time.Duration) (time.Time, error) {
	startAt = strings.TrimSpace(startAt)
	if startAt == "" {
		return time.Now().Add(startAfter), nil
	}
	if t, err := time.Parse(time.RFC3339, startAt); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04:05", startAt, time.Local); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("invalid start-at: %s", startAt)
}

func main() {
	cReplicas := pflag.Int("replicas", 1, "number of users")
	cConcurrency := pflag.Int("concurrency", 50, "max concurrent requests")
	cBaseURL := pflag.String("base-url", "http://localhost:8080", "api base url, e.g. http://localhost:8080")
	cUsernamePrefix := pflag.String("username-prefix", "user", "username prefix")
	cPassword := pflag.String("password", "123456", "user password")
	cStartIndex := pflag.Int("start", 1, "start index for username")
	cCompetitionID := pflag.Int("competition-id", 0, "competition id")
	cStartAt := pflag.String("start-at", "", "start time, RFC3339 or '2006-01-02 15:04:05' (local)")
	cStartAfter := pflag.Duration("start-after", 0, "delay duration before starting competition")
	pflag.Parse()

	if *cReplicas <= 0 {
		return
	}
	if *cStartIndex <= 0 {
		*cStartIndex = 1
	}
	if *cConcurrency <= 0 {
		*cConcurrency = 1
	}
	if *cCompetitionID <= 0 {
		panic("competition-id is required")
	}
	if strings.TrimSpace(*cUsernamePrefix) == "" {
		panic("username-prefix is empty")
	}
	if strings.TrimSpace(*cPassword) == "" {
		panic("password is empty")
	}

	startTime, err := parseStartTime(*cStartAt, *cStartAfter)
	if err != nil {
		panic(err)
	}
	fmt.Printf("start competition at: %s\n", startTime.Format(time.RFC3339Nano))

	httpClient := &http.Client{Timeout: 10 * time.Second}
	ctx := context.Background()

	sessions := make([]*userSession, *cReplicas)
	sem := make(chan struct{}, *cConcurrency)
	var wg sync.WaitGroup

	for i := 0; i < *cReplicas; i++ {
		index := *cStartIndex + i
		username := fmt.Sprintf("%s%d", *cUsernamePrefix, index)
		sess := &userSession{Username: username}
		sessions[i] = sess

		wg.Add(1)
		go func(s *userSession) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			token, _, err := login(ctx, httpClient, *cBaseURL, s.Username, *cPassword)
			if err != nil {
				s.LoginError = err
				return
			}
			s.BearerToken = token
		}(sess)
	}
	wg.Wait()

	var loginOK int
	for _, s := range sessions {
		if s.LoginError == nil && s.BearerToken != "" {
			loginOK++
		}
	}
	fmt.Printf("login finished: ok=%d failed=%d\n", loginOK, *cReplicas-loginOK)
	if loginOK == 0 {
		panic("no users logged in successfully")
	}

	startCh := make(chan struct{})
	wait := time.Until(startTime)
	if wait > 0 {
		time.AfterFunc(wait, func() { close(startCh) })
		fmt.Printf("waiting %s...\n", wait.String())
	} else {
		close(startCh)
	}

	var startWg sync.WaitGroup
	for _, sess := range sessions {
		if sess.LoginError != nil || sess.BearerToken == "" {
			continue
		}
		startWg.Add(1)
		go func(s *userSession) {
			defer startWg.Done()
			<-startCh

			sem <- struct{}{}
			defer func() { <-sem }()

			token, resp, err := startCompetition(ctx, httpClient, *cBaseURL, s.BearerToken, *cCompetitionID)
			if resp != nil {
				s.StartCompetitionResult = resp
			}
			if err != nil {
				s.StartCompetitionError = err
				return
			}
			s.CompetitionJWTToken = token
		}(sess)
	}
	startWg.Wait()

	var startOK int
	for _, s := range sessions {
		if s.LoginError == nil && s.StartCompetitionError == nil && s.CompetitionJWTToken != "" {
			startOK++
		}
	}
	fmt.Printf("start competition finished: ok=%d failed=%d\n", startOK, loginOK-startOK)
	if startOK != loginOK {
		for _, s := range sessions {
			if s.LoginError != nil {
				continue
			}
			if s.StartCompetitionError != nil {
				fmt.Printf("start failed: %s: %v\n", s.Username, s.StartCompetitionError)
			}
		}
	}
}
