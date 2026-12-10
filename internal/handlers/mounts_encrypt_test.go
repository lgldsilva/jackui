package handlers

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/local"
)

const testMasterKeyEnv = "JACKUI_ATREST_MASTER_KEY"

func encRouter(cfg *config.Config, path string, canEncrypt bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	pred := func() bool { return canEncrypt }
	router.GET("/api/mounts", MountsGet(cfg))
	router.PUT("/api/mounts", mountsUpdate(cfg, path, nil, pred))
	router.GET("/api/enc/status", encStatus(cfg, pred))
	return router
}

type errBody struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

func decodeErr(t *testing.T, w *httptest.ResponseRecorder) errBody {
	t.Helper()
	var b errBody
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
	return b
}

// loadEncryptedConfig writes a config.yaml with Media already encrypted and
// loads it with a (dummy, all-zero) master key so Load's Validate passes.
func loadEncryptedConfig(t *testing.T) (*config.Config, string) {
	t.Helper()
	disableAIEnv(t)
	path := t.TempDir() + "/config.yaml"
	yaml := "port: 8989\nexternal:\n  mounts:\n    - name: Media\n      path: /mnt/media\n      encrypt: true\n"
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(testMasterKeyEnv, base64.StdEncoding.EncodeToString(make([]byte, 32)))
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, path
}

func TestMountsUpdate_NewEncryptWithoutKey_Refused(t *testing.T) {
	cfg := &config.Config{}
	cfg.External.Mounts = []config.ExternalMount{{Name: "Media", Path: "/mnt/media"}}
	path := t.TempDir() + "/config.yaml"
	router := encRouter(cfg, path, false)

	w := putMounts(t, router, []config.ExternalMount{{Name: "Media", Path: "/mnt/media", Encrypt: true}})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body %s", w.Code, w.Body.String())
	}
	b := decodeErr(t, w)
	if b.Code != codeEncryptRequiresMasterKey {
		t.Errorf("code = %q", b.Code)
	}
	if !strings.Contains(b.Error, `"Media"`) || !strings.Contains(b.Error, testMasterKeyEnv) {
		t.Errorf("message must name the mount and the variable: %q", b.Error)
	}
	if got := getMounts(t, router); len(got) != 1 || got[0].Encrypt {
		t.Errorf("config changed on refusal: %+v", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("config file written on refusal (stat err %v)", err)
	}
}

func TestMountsUpdate_NewEncryptedMountWithoutKey_Refused(t *testing.T) {
	cfg := &config.Config{}
	router := encRouter(cfg, t.TempDir()+"/config.yaml", false)
	w := putMounts(t, router, []config.ExternalMount{{Name: "Vault", Path: "/mnt/v", Encrypt: true}})
	if w.Code != http.StatusBadRequest || decodeErr(t, w).Code != codeEncryptRequiresMasterKey {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestMountsUpdate_NewEncryptWithKey_Saved(t *testing.T) {
	cfg := &config.Config{}
	cfg.External.Mounts = []config.ExternalMount{{Name: "Media", Path: "/mnt/media"}}
	router := encRouter(cfg, t.TempDir()+"/config.yaml", true)

	w := putMounts(t, router, []config.ExternalMount{{Name: "Media", Path: "/mnt/media", Encrypt: true}})
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", w.Code, w.Body.String())
	}
	if got := getMounts(t, router); len(got) != 1 || !got[0].Encrypt {
		t.Errorf("encrypt not applied: %+v", got)
	}
}

func TestMountsUpdate_AlreadyEncryptedWithoutKey_NotRefused(t *testing.T) {
	cfg, path := loadEncryptedConfig(t)
	router := encRouter(cfg, path, false)
	// Re-saving the same encrypted mount (plus an unrelated plaintext one)
	// is not "newly enabling" encryption — it must not be refused.
	w := putMounts(t, router, []config.ExternalMount{
		{Name: "Media", Path: "/mnt/media", Encrypt: true},
		{Name: "Other", Path: "/mnt/other"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", w.Code, w.Body.String())
	}
}

func TestMountsUpdate_RenamedEncryptedMount_NotRefused(t *testing.T) {
	cfg, path := loadEncryptedConfig(t)
	router := encRouter(cfg, path, false)
	w := putMounts(t, router, []config.ExternalMount{{Name: "Films", Path: "/mnt/media/", Encrypt: true}})
	if w.Code != http.StatusOK {
		t.Fatalf("rename keeps identity via path; status = %d body %s", w.Code, w.Body.String())
	}
}

func TestMountsUpdate_DisableEncryption_ConflictCode(t *testing.T) {
	cfg, path := loadEncryptedConfig(t)
	router := encRouter(cfg, path, true)
	w := putMounts(t, router, []config.ExternalMount{{Name: "Media", Path: "/mnt/media"}})
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body %s", w.Code, w.Body.String())
	}
	if b := decodeErr(t, w); b.Code != codeEncryptDisableBlocked {
		t.Errorf("code = %q", b.Code)
	}
	if got := getMounts(t, router); len(got) != 1 || !got[0].Encrypt {
		t.Errorf("config not rolled back: %+v", got)
	}
}

func TestEncStatus_ReportsKeyAndMounts(t *testing.T) {
	cfg := &config.Config{}
	cfg.External.Mounts = []config.ExternalMount{
		{Name: "Media", Path: "/mnt/media", Encrypt: true},
		{Name: "Plain", Path: "/mnt/plain"},
	}
	for _, can := range []bool{true, false} {
		router := encRouter(cfg, "", can)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/enc/status", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d", w.Code)
		}
		var got struct {
			MasterKeyConfigured bool             `json:"masterKeyConfigured"`
			Mounts              []EncMountStatus `json:"mounts"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		want := []EncMountStatus{{Name: "Media", Encrypted: true}, {Name: "Plain"}}
		if got.MasterKeyConfigured != can || len(got.Mounts) != 2 || got.Mounts[0] != want[0] || got.Mounts[1] != want[1] {
			t.Errorf("can=%v: got %+v", can, got)
		}
	}
}

func TestEncStatus_EmptyMountsIsArray(t *testing.T) {
	router := encRouter(&config.Config{}, "", false)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/api/enc/status", nil))
	if !strings.Contains(w.Body.String(), `"mounts":[]`) {
		t.Errorf("mounts must be [] not null: %s", w.Body.String())
	}
}

func TestBrowserCanEncrypt(t *testing.T) {
	if browserCanEncrypt(nil)() {
		t.Error("nil browser must not be able to encrypt")
	}
	if browserCanEncrypt(local.NewBrowser(nil))() {
		t.Error("browser without crypto must not be able to encrypt")
	}
	// Production wiring: EncStatus over a crypto-less browser reports false.
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/s", EncStatus(&config.Config{}, local.NewBrowser(nil)))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/s", nil))
	if !strings.Contains(w.Body.String(), `"masterKeyConfigured":false`) {
		t.Errorf("body %s", w.Body.String())
	}
}
