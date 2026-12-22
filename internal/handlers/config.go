package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/jackett"
	"github.com/lgldsilva/jackui/internal/streamer"
)

type configResponse struct {
	Port         int                      `json:"port"`
	Jackett      jackettConfigResponse    `json:"jackett"`
	Clients      []downloadClientResponse `json:"downloadClients"`
	EnvOverrides map[string]string        `json:"envOverrides,omitempty"`
}

type jackettConfigResponse struct {
	URL string `json:"url"`
	// APIKey is omitted from GET responses (never echo the secret back, same as
	// download-client passwords). On PUT, an empty APIKey means "keep current".
	APIKey string `json:"apiKey,omitempty"`
	// APIKeySet tells the UI a key is stored without revealing it, so it can
	// show a "configured — leave blank to keep" hint instead of an empty field.
	APIKeySet bool `json:"apiKeySet,omitempty"`
}

type downloadClientResponse struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
	Default  bool   `json:"default"`
}

// configUpdateRequest has pointers so an omitted (or null) field keeps its value.
// A client list that is sent replaces the whole list.
type configUpdateRequest struct {
	Port    *int `json:"port"`
	Jackett struct {
		URL    *string `json:"url"`
		APIKey string  `json:"apiKey"`
	} `json:"jackett"`
	Clients *[]downloadClientResponse `json:"downloadClients"`
}

// GetConfig handles GET /api/config
func GetConfig(cfg *config.Config, configPath string) gin.HandlerFunc {
	return func(c *gin.Context) {
		saved := cfg.DownloadClientsSnapshot()
		jackettURL, jackettKey := cfg.JackettSnapshot()
		clients := make([]downloadClientResponse, 0, len(saved))
		for _, dc := range saved {
			clients = append(clients, downloadClientResponse{
				ID:       dc.ID,
				Name:     dc.Name,
				Type:     dc.Type,
				URL:      dc.URL,
				Username: dc.Username,
				// Omit password in response for security
				Default: dc.Default,
			})
		}

		c.JSON(http.StatusOK, configResponse{
			Port: cfg.PortSnapshot(),
			Jackett: jackettConfigResponse{
				URL: jackettURL,
				// Never echo the key back; just signal whether one is set.
				APIKeySet: jackettKey != "",
			},
			Clients:      clients,
			EnvOverrides: config.ActiveEnvOverrides(),
		})
	}
}

// UpdateConfig handles PUT /api/config
func UpdateConfig(cfg *config.Config, configPath string, jackettClient *jackett.Client, streamSrv *streamer.Streamer) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req configUpdateRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid request body")
			return
		}

		defer config.LockSettings()()
		err := cfg.UpdateAndSave(configPath, func(c *config.Config) func(*config.Config) {
			port, saved, clients := c.Port, c.Jackett, c.DownloadClients
			applyConfigUpdates(c, &req)
			return func(c *config.Config) { c.Port, c.Jackett, c.DownloadClients = port, saved, clients }
		})
		if err != nil {
			respondSettingsError(c, err)
			return
		}

		// Update live Jackett client so searches use the new URL/key.
		jackettURL, jackettKey := cfg.JackettSnapshot()
		if jackettClient != nil {
			jackettClient.SetEndpoint(jackettURL, jackettKey)
		}
		// Update the SSRF guard's trusted address + injected apikey so torrent
		// fetches follow the saved Jackett config — including a cleared URL,
		// which must stop trusting the previous host.
		if streamSrv != nil {
			streamSrv.UpdateJackett(jackettURL, jackettKey)
		}

		c.JSON(http.StatusOK, gin.H{"message": "config saved successfully"})
	}
}

func applyConfigUpdates(cfg *config.Config, req *configUpdateRequest) {
	if req.Port != nil {
		cfg.Port = *req.Port
	}
	if req.Jackett.URL != nil {
		cfg.Jackett.URL = *req.Jackett.URL
	}
	if req.Jackett.APIKey != "" {
		cfg.Jackett.APIKey = req.Jackett.APIKey
	}
	if req.Clients != nil {
		cfg.DownloadClients = mergeDownloadClients(cfg.DownloadClients, *req.Clients)
	}
}

func mergeDownloadClients(existing []config.DownloadClient, reqClients []downloadClientResponse) []config.DownloadClient {
	out := make([]config.DownloadClient, 0, len(reqClients))
	for _, dc := range reqClients {
		password := resolveClientPassword(dc.Password, dc.ID, existing)
		out = append(out, config.DownloadClient{
			ID:       dc.ID,
			Name:     dc.Name,
			Type:     dc.Type,
			URL:      dc.URL,
			Username: dc.Username,
			Password: password,
			Default:  dc.Default,
		})
	}
	return out
}

func resolveClientPassword(password, id string, existing []config.DownloadClient) string {
	if password != "" {
		return password
	}
	for _, e := range existing {
		if e.ID == id {
			return e.Password
		}
	}
	return ""
}

// TestJackett handles POST /api/config/test. An optional {url, apiKey} body lets
// the UI probe credentials BEFORE saving them (so the search/settings "Testar"
// button can validate without a destructive write); when absent — or a field is
// empty — it falls back to the saved config, so an empty apiKey means "use the
// stored key" (matching the save semantics).
func TestJackett(cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		url, apiKey := cfg.JackettSnapshot()
		var body struct {
			URL    string `json:"url"`
			APIKey string `json:"apiKey"`
		}
		if err := c.ShouldBindJSON(&body); err == nil {
			if body.URL != "" {
				url = body.URL
			}
			if body.APIKey != "" {
				apiKey = body.APIKey
			}
		}
		client := jackett.New(url, apiKey)
		if err := client.TestConnection(); err != nil {
			httpshared.RespondErrorFields(c, http.StatusBadGateway, err, gin.H{"success": false})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "connection successful", "success": true})
	}
}
