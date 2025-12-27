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
	"time"

	"github.com/spf13/pflag"
)

type createUserRequest struct {
	Username string `json:"username"`
	Realname string `json:"realname"`
	Role     int    `json:"role"`
}

type ojAPIResponse struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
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

func createUser(ctx context.Context, httpClient *http.Client, baseURL, bearerToken, username, realname string, role int) (*ojAPIResponse, error) {
	u, err := url.Parse(strings.TrimRight(baseURL, "/") + "/api/online-judge-controller")
	if err != nil {
		return nil, fmt.Errorf("parse base url: %w", err)
	}
	q := u.Query()
	q.Set("cmd", "CreateUser")
	u.RawQuery = q.Encode()

	bodyBytes, err := json.Marshal(createUserRequest{
		Username: username,
		Realname: realname,
		Role:     role,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if bearerToken != "" {
		req.Header.Set("Authorization", bearerToken)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("http %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var apiResp ojAPIResponse
	if err := json.Unmarshal(respBody, &apiResp); err != nil {
		return nil, fmt.Errorf("decode response: %w (raw=%s)", err, strings.TrimSpace(string(respBody)))
	}
	return &apiResp, nil
}

func batchCreateNormalUsers(ctx context.Context, baseURL, adminToken, usernamePrefix, realnamePrefix string, startIndex, replicas int) error {
	if replicas <= 0 {
		return nil
	}
	if startIndex <= 0 {
		startIndex = 1
	}
	if usernamePrefix == "" {
		usernamePrefix = "user"
	}
	if realnamePrefix == "" {
		realnamePrefix = "用户"
	}

	bearer := normalizeBearerToken(adminToken)
	if bearer == "" {
		return errors.New("empty admin token")
	}

	httpClient := &http.Client{Timeout: 10 * time.Second}
	var failed []string
	for i := 0; i < replicas; i++ {
		index := startIndex + i
		username := fmt.Sprintf("%s%d", usernamePrefix, index)
		realname := fmt.Sprintf("%s%d", realnamePrefix, index)

		apiResp, err := createUser(ctx, httpClient, baseURL, bearer, username, realname, 0)
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", username, err))
			continue
		}
		if apiResp.Code != 200 {
			failed = append(failed, fmt.Sprintf("%s: code=%d message=%s", username, apiResp.Code, apiResp.Message))
			continue
		}
		fmt.Printf("created user: %s\n", username)
	}

	if len(failed) > 0 {
		return fmt.Errorf("batch create finished with %d failures: %s", len(failed), strings.Join(failed, "; "))
	}
	return nil
}

func main() {
	cReplicas := pflag.Int("replicas", 1, "number of users")
	cToken := pflag.String("token", "eyJhbGciOiJIUzUxMiIsInR5cCI6IkpXVCJ9.eyJleHAiOjE3NjcxMDY0MDcsIlVzZXJJZCI6MSwiU3NpZCI6IjE5ZDFkMTdhLTYxNGUtNGVlZC04ZjhhLTJkNThiNTQ1Y2RmNCIsIlVzZXJBZ2VudCI6Ik1vemlsbGEvNS4wIChXaW5kb3dzIE5UIDEwLjA7IFdpbjY0OyB4NjQpIEFwcGxlV2ViS2l0LzUzNy4zNiAoS0hUTUwsIGxpa2UgR2Vja28pIENocm9tZS8xNDMuMC4wLjAgU2FmYXJpLzUzNy4zNiBFZGcvMTQzLjAuMC4wIiwiVG9rZW5WZXJzaW9uIjoxfQ.Iy2qabY4ovy_ukoxK76aOQbgwchJNZwLvhpSLH2gjuXupAzYI2FOfXHWmGP-R80s9nfAkXDHYblfKhM88Dfngg", "admin token")
	cBaseURL := pflag.String("base-url", "http://localhost:8080", "api base url, e.g. http://localhost:8080")
	cUsernamePrefix := pflag.String("username-prefix", "user", "username prefix")
	cRealnamePrefix := pflag.String("realname-prefix", "用户", "realname prefix")
	cStartIndex := pflag.Int("start", 1, "start index for username/realname")
	pflag.Parse()

	ctx := context.Background()
	if err := batchCreateNormalUsers(ctx, *cBaseURL, *cToken, *cUsernamePrefix, *cRealnamePrefix, *cStartIndex, *cReplicas); err != nil {
		panic(err)
	}
}
