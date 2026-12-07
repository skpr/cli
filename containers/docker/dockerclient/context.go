package dockerclient

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// contextHost resolves the Docker daemon host from the active Docker CLI context,
// mirroring how the docker CLI picks its endpoint. This is required for setups such
// as Docker Desktop on macOS, where the daemon socket lives at
// ~/.docker/run/docker.sock and is only reachable via the "desktop-linux" context.
//
// Returns an empty string when no context applies (eg. the "default" context),
// in which case the client library's defaults should be used.
func contextHost() (string, error) {
	// DOCKER_HOST always wins, same as the docker CLI.
	if os.Getenv("DOCKER_HOST") != "" {
		return "", nil
	}

	configDir, err := dockerConfigDir()
	if err != nil {
		return "", err
	}

	name := os.Getenv("DOCKER_CONTEXT")
	if name == "" {
		name, err = currentContext(configDir)
		if err != nil {
			return "", err
		}
	}

	if name == "" || name == "default" {
		return "", nil
	}

	sum := sha256.Sum256([]byte(name))
	metaPath := filepath.Join(configDir, "contexts", "meta", hex.EncodeToString(sum[:]), "meta.json")

	data, err := os.ReadFile(metaPath)
	if err != nil {
		return "", err
	}

	var meta struct {
		Endpoints map[string]struct {
			Host string `json:"Host"`
		} `json:"Endpoints"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return "", err
	}

	return meta.Endpoints["docker"].Host, nil
}

func dockerConfigDir() (string, error) {
	if dir := os.Getenv("DOCKER_CONFIG"); dir != "" {
		return dir, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(home, ".docker"), nil
}

func currentContext(configDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(configDir, "config.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}

	var config struct {
		CurrentContext string `json:"currentContext"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return "", err
	}

	return config.CurrentContext, nil
}
