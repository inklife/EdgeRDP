package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type APIClient struct {
	baseURL string
	client  *http.Client
}

func NewAPIClient(baseURL string) *APIClient {
	return &APIClient{
		baseURL: baseURL,
		client:  &http.Client{Timeout: 10 * time.Second},
	}
}

func (c *APIClient) Login(password, subdomain string) (map[string]any, error) {
	body, _ := json.Marshal(map[string]string{"password": password, "subdomain": subdomain})
	resp, err := c.client.Post(c.baseURL+"/api/agent/login", "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("login failed: %s", string(data))
	}
	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func (c *APIClient) Heartbeat(password, subdomain, agentVersion string) error {
	body, _ := json.Marshal(map[string]string{"password": password, "subdomain": subdomain, "agent_version": agentVersion})
	resp, err := c.client.Post(c.baseURL+"/api/agent/heartbeat", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		data, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("heartbeat failed: %s", string(data))
	}
	return nil
}
