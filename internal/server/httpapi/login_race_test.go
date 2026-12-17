package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/pkg/api"
	"avcs/pkg/api/apierr"
)

// parallelLogins sends the logins at once and counts the codes of the answers.
func (e *authEnv) parallelLogins(t *testing.T, logins []string, password string) map[apierr.Code]int {
	t.Helper()
	codes := make(chan apierr.Code, len(logins))
	errs := make(chan error, len(logins))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, login := range logins {
		wg.Go(func() {
			<-start
			code, err := e.rawLogin(login, password)
			if err != nil {
				errs <- err
				return
			}
			codes <- code
		})
	}
	close(start)
	wg.Wait()
	close(codes)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	out := map[apierr.Code]int{}
	for c := range codes {
		out[c]++
	}
	return out
}

// rawLogin is login without require, for other goroutines: the code of the
// error, or "" for a success.
func (e *authEnv) rawLogin(login, password string) (apierr.Code, error) {
	body, err := json.Marshal(api.LoginRequest{Login: login, Password: password})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, e.ts.URL+"/api/v1/auth/login", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set(api.HeaderClient, clientHeader)
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck // the body is read below; a failure to close changes nothing here
	if resp.StatusCode == http.StatusOK {
		return "", nil
	}
	var answer apierr.Response
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		return "", fmt.Errorf("decode the answer %d: %w", resp.StatusCode, err)
	}
	if answer.Error == nil {
		return "", fmt.Errorf("the answer %d has no error", resp.StatusCode)
	}
	return answer.Error.Code, nil
}

// Review V1: parallel attempts do not get past the limit of failures (03 §4):
// the check and the record of an attempt are one transaction.
func TestLoginLockoutWithParallelAttempts(t *testing.T) {
	t.Run("one login", func(t *testing.T) {
		e := newAuthEnv(t)
		e.seed(t, "ivan", "ivan-password", false, false)
		logins := make([]string, 12)
		for i := range logins {
			logins[i] = "ivan"
		}
		got := e.parallelLogins(t, logins, "wrong-password")
		require.Equal(t, map[apierr.Code]int{apierr.Unauthenticated: 5, apierr.RateLimited: 7}, got)
		wantError(t, e.login(t, "ivan", "ivan-password"), apierr.RateLimited)
	})
	t.Run("one address", func(t *testing.T) {
		e := newAuthEnv(t)
		logins := make([]string, 30)
		for i := range logins {
			logins[i] = fmt.Sprintf("nobody-%d", i)
		}
		got := e.parallelLogins(t, logins, "wrong-password")
		require.Equal(t, map[apierr.Code]int{apierr.Unauthenticated: 20, apierr.RateLimited: 10}, got)
	})
}
