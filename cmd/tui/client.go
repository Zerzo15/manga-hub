package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mangahub/internal/models"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
)

type APIError struct {
	Error string `json:"error"`
}

type APIClient struct {
	BaseURL   string
	Token     string
	SessionID string
	Http      *http.Client
}

func (c *APIClient) newRequest(method, path string, body io.Reader) (*http.Request, error) {
	return c.newRequestURL(method, c.BaseURL+path, body)
}

func (c *APIClient) newRequestURL(method, targetURL string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(context.Background(), method, targetURL, body)
	if err != nil {
		return nil, err
	}

	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if c.SessionID != "" {
		req.Header.Set("X-Session-ID", c.SessionID)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func responseError(resp *http.Response) error {
	var apiErr APIError
	if err := json.NewDecoder(resp.Body).Decode(&apiErr); err == nil && apiErr.Error != "" {
		return fmt.Errorf("%s", apiErr.Error)
	}
	return fmt.Errorf("request failed with status code %d", resp.StatusCode)
}

func NewAPIClient(baseURL string) *APIClient {
	return &APIClient{
		BaseURL:   baseURL,
		SessionID: uuid.NewString(),
		Http:      &http.Client{Timeout: 5 * time.Second},
	}
}

// ResetSession clears the active auth token and assigns a fresh session ID.
func (c *APIClient) ResetSession() {
	c.Token = ""
	c.SessionID = uuid.NewString()
}

func (c *APIClient) Register(username, password string) error {
	body, err := json.Marshal(models.AuthRequest{
		Username: username,
		Password: password,
	})
	if err != nil {
		return err
	}

	req, err := c.newRequest("POST", "/api/auth/register", bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := c.Http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		return responseError(resp)
	}
	resp.Body.Close()

	//automatically log the user in after the register
	if err := c.Login(username, password); err != nil {
		return fmt.Errorf("error login after register: %v", err)
	}

	return nil
}

func (c *APIClient) Login(username, password string) error {
	body, err := json.Marshal(models.AuthRequest{
		Username: username,
		Password: password,
	})
	if err != nil {
		return err
	}

	req, err := c.newRequest("POST", "/api/auth/login", bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := c.Http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return responseError(resp)
	}

	var res struct {
		Token string `json:"token"`
	}
	//read the raw json byte stream from the server's respond
	//parse the json to populate newly created res struct
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return err
	}

	c.Token = res.Token
	return nil
}

func (c *APIClient) GetLibrary() ([]models.LibraryItem, error) {
	req, err := c.newRequest("GET", "/api/library", nil)
	if err != nil {
		return nil, err
	}

	resp, err := c.Http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, responseError(resp)
	}

	var items []models.LibraryItem
	err = json.NewDecoder(resp.Body).Decode(&items)

	return items, err
}

func (c *APIClient) AddToLibrary(mangaID int64, status string) (models.LibraryItem, error) {
	body, err := json.Marshal(models.AddLibraryRequest{
		MangaID: mangaID,
		Status:  status,
	})
	if err != nil {
		return models.LibraryItem{}, err
	}

	req, err := c.newRequest("POST", "/api/library", bytes.NewReader(body))
	if err != nil {
		return models.LibraryItem{}, err
	}

	resp, err := c.Http.Do(req)
	if err != nil {
		return models.LibraryItem{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		return models.LibraryItem{}, responseError(resp)
	}

	var res models.LibraryItem
	err = json.NewDecoder(resp.Body).Decode(&res)

	return res, err
}

func (c *APIClient) UpdateProgress(mangaID int64, currChap int, status string) (models.LibraryItem, error) {
	body, err := json.Marshal(models.UpdateProgressRequest{
		CurrentChapter: &currChap,
		Status:         status,
	})
	if err != nil {
		return models.LibraryItem{}, err
	}

	req, err := c.newRequest("PUT", fmt.Sprintf("/api/library/%v/progress", mangaID), bytes.NewReader(body))
	if err != nil {
		return models.LibraryItem{}, err
	}

	resp, err := c.Http.Do(req)
	if err != nil {
		return models.LibraryItem{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return models.LibraryItem{}, responseError(resp)
	}

	var res models.LibraryItem
	err = json.NewDecoder(resp.Body).Decode(&res)

	return res, err
}

func (c *APIClient) DeleteManga(mangaID int64) error {
	req, err := c.newRequest("DELETE", fmt.Sprintf("/api/library/%v", mangaID), nil)
	if err != nil {
		return err
	}

	resp, err := c.Http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return responseError(resp)
	}

	//delete sucessful
	return nil
}

func (c *APIClient) SearchManga(query string) ([]models.Manga, error) {
	u, err := url.Parse(c.BaseURL)
	if err != nil {
		return nil, err
	}
	u = u.JoinPath("api", "manga")
	if query != "" {
		params := url.Values{}
		params.Set("q", query)
		u.RawQuery = params.Encode()
	}

	req, err := c.newRequestURL("GET", u.String(), nil)
	if err != nil {
		return nil, err
	}

	resp, err := c.Http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, responseError(resp)
	}

	var items []models.Manga
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		return nil, err
	}
	return items, nil
}

func (c *APIClient) GetManga(id int64) (models.Manga, error) {
	req, err := c.newRequest("GET", fmt.Sprintf("/api/manga/%d", id), nil)
	if err != nil {
		return models.Manga{}, err
	}

	resp, err := c.Http.Do(req)
	if err != nil {
		return models.Manga{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return models.Manga{}, responseError(resp)
	}

	var manga models.Manga
	if err := json.NewDecoder(resp.Body).Decode(&manga); err != nil {
		return models.Manga{}, err
	}
	return manga, nil
}
