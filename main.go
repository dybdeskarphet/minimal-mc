package main

import (
	"crypto/sha512"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

//go:embed server.properties.default
var defaultServerProperties []byte

const (
	dataDir         = "/data"
	stateFile       = "/data/.mc-bootstrap-state"
	managedModsFile = "/data/.managed-mods"
	launcherJar     = "/data/fabric-server-launch.jar"
	javaBin         = "/opt/jre/bin/java"
	lazymcBin       = "/usr/local/bin/lazymc"
	lazymcVersion   = "0.2.11"
)

var httpClient = &http.Client{Timeout: 2 * time.Minute}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getJSON(rawURL string, out any) error {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "minimal-mc/1.0 (https://github.com/dybdeskarphet/minimal-mc)")

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: status %s", rawURL, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func downloadFile(rawURL, dest, expectedSHA512 string) error {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "minimal-mc/1.0 (https://github.com/dybdeskarphet/minimal-mc)")

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: status %s", rawURL, resp.Status)
	}

	tmp := dest + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}

	h := sha512.New()
	var w io.Writer = f
	if expectedSHA512 != "" {
		w = io.MultiWriter(f, h)
	}

	if _, err := io.Copy(w, resp.Body); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}

	if expectedSHA512 != "" {
		got := hex.EncodeToString(h.Sum(nil))
		if !strings.EqualFold(got, expectedSHA512) {
			_ = os.Remove(tmp)
			return fmt.Errorf("sha512 mismatch for %s: got %s, want %s", filepath.Base(dest), got, expectedSHA512)
		}
	}
	return os.Rename(tmp, dest)
}

func requireEULA() error {
	if !strings.EqualFold(os.Getenv("EULA"), "true") {
		return errors.New("you must accept the Minecraft EULA by setting EULA=TRUE")
	}
	return os.WriteFile(filepath.Join(dataDir, "eula.txt"), []byte("eula=true\n"), 0o644)
}

func fetchFabricLauncher(mcVersion string) error {
	fmt.Printf("[minimal-mc] Resolving Fabric launcher for Minecraft %s...\n", mcVersion)

	var loaders []struct {
		Loader struct {
			Version string `json:"version"`
			Stable  bool   `json:"stable"`
		} `json:"loader"`
	}
	if err := getJSON("https://meta.fabricmc.net/v2/versions/loader/"+url.PathEscape(mcVersion), &loaders); err != nil {
		return err
	}
	var loaderVer string
	for _, l := range loaders {
		if l.Loader.Stable {
			loaderVer = l.Loader.Version
			break
		}
	}
	if loaderVer == "" {
		return fmt.Errorf("no stable Fabric loader found for Minecraft %s", mcVersion)
	}

	var installers []struct {
		Version string `json:"version"`
		Stable  bool   `json:"stable"`
	}
	if err := getJSON("https://meta.fabricmc.net/v2/versions/installer", &installers); err != nil {
		return err
	}
	var installerVer string
	for _, ins := range installers {
		if ins.Stable {
			installerVer = ins.Version
			break
		}
	}
	if installerVer == "" {
		return errors.New("no stable Fabric installer found")
	}

	jarURL := fmt.Sprintf("https://meta.fabricmc.net/v2/versions/loader/%s/%s/%s/server/jar",
		url.PathEscape(mcVersion), url.PathEscape(loaderVer), url.PathEscape(installerVer))
	if err := downloadFile(jarURL, launcherJar, ""); err != nil {
		return err
	}
	fmt.Printf("[minimal-mc] Installed Fabric %s (installer %s)\n", loaderVer, installerVer)
	return nil
}

func syncModrinthMods(mcVersion, modList string) error {
	modsDir := filepath.Join(dataDir, "mods")
	if err := os.MkdirAll(modsDir, 0o755); err != nil {
		return err
	}

	if old, err := os.ReadFile(managedModsFile); err == nil {
		for _, line := range strings.Split(string(old), "\n") {
			name := strings.TrimSpace(line)
			if name != "" {
				_ = os.Remove(filepath.Join(modsDir, name))
			}
		}
	}

	var managed []string
	for _, rawSlug := range strings.Split(modList, ",") {
		slug := strings.TrimSpace(rawSlug)
		if slug == "" {
			continue
		}
		fmt.Printf("[minimal-mc] Fetching Modrinth mod '%s' for %s...\n", slug, mcVersion)

		q := url.Values{}
		q.Set("game_versions", fmt.Sprintf("[%q]", mcVersion))
		q.Set("loaders", `["fabric"]`)
		apiURL := fmt.Sprintf("https://api.modrinth.com/v2/project/%s/version?%s", url.PathEscape(slug), q.Encode())

		var versions []struct {
			Files []struct {
				Filename string `json:"filename"`
				URL      string `json:"url"`
				Primary  bool   `json:"primary"`
				Hashes   struct {
					SHA512 string `json:"sha512"`
				} `json:"hashes"`
			} `json:"files"`
		}
		if err := getJSON(apiURL, &versions); err != nil {
			return err
		}
		if len(versions) == 0 || len(versions[0].Files) == 0 {
			return fmt.Errorf("no Modrinth version found for '%s' on %s (fabric)", slug, mcVersion)
		}

		chosen := versions[0].Files[0]
		for _, f := range versions[0].Files {
			if f.Primary {
				chosen = f
				break
			}
		}
		dest := filepath.Join(modsDir, filepath.Base(chosen.Filename))
		if err := downloadFile(chosen.URL, dest, chosen.Hashes.SHA512); err != nil {
			return err
		}
		managed = append(managed, filepath.Base(chosen.Filename))
	}

	return os.WriteFile(managedModsFile, []byte(strings.Join(managed, "\n")+"\n"), 0o644)
}

func bootstrapIfNeeded(mcVersion, modList string) error {
	desired := mcVersion + "|" + modList
	currentBytes, _ := os.ReadFile(stateFile)
	current := strings.TrimSpace(string(currentBytes))
	_, jarErr := os.Stat(launcherJar)

	if jarErr != nil || current != desired {
		if err := fetchFabricLauncher(mcVersion); err != nil {
			return err
		}
		if err := syncModrinthMods(mcVersion, modList); err != nil {
			return err
		}
		if err := os.WriteFile(stateFile, []byte(desired+"\n"), 0o644); err != nil {
			return err
		}
	}

	propsPath := filepath.Join(dataDir, "server.properties")
	if _, err := os.Stat(propsPath); errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(propsPath, defaultServerProperties, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func runLazymc(mcVersion, mcProtocol, xms, xmx, jvmOpts string) error {
	pubAddr := envOr("LAZY_PUBLIC_ADDR", "0.0.0.0:25565")
	srvPort := envOr("LAZY_SERVER_PORT", "25566")
	sleepAfter := envOr("LAZY_SLEEP_AFTER", "600")
	minOnline := envOr("LAZY_MIN_ONLINE", "60")
	wakeWhitelist := envOr("LAZY_WAKE_WHITELIST", "true")
	motdSleeping := strings.ReplaceAll(os.Getenv("LAZY_MOTD_SLEEPING"), `\n`, "\n")
	motdStarting := strings.ReplaceAll(os.Getenv("LAZY_MOTD_STARTING"), `\n`, "\n")
	motdStopping := strings.ReplaceAll(os.Getenv("LAZY_MOTD_STOPPING"), `\n`, "\n")
	motdFromServer := envOr("LAZY_MOTD_FROM_SERVER", "true")

	javaCmd := fmt.Sprintf("%s -Xms%s -Xmx%s %s -jar %s nogui --port %s",
		javaBin, xms, xmx, strings.TrimSpace(jvmOpts), launcherJar, srvPort)

	var motdBlock strings.Builder
	if motdSleeping != "" || motdStarting != "" || motdStopping != "" {
		motdBlock.WriteString("\n[motd]\n")
		if motdSleeping != "" {
			fmt.Fprintf(&motdBlock, "sleeping = %q\n", motdSleeping)
		}
		if motdStarting != "" {
			fmt.Fprintf(&motdBlock, "starting = %q\n", motdStarting)
		}
		if motdStopping != "" {
			fmt.Fprintf(&motdBlock, "stopping = %q\n", motdStopping)
		}
		fmt.Fprintf(&motdBlock, "from_server = %s\n", motdFromServer)
	}

	cfg := fmt.Sprintf(`[config]
version = %q

[public]
address = %q
version = %q
protocol = %s

[server]
address = "127.0.0.1:%s"
directory = %q
command = %q
freeze_process = false
wake_on_start = false
probe_on_start = false
forge = false
start_timeout = 300
stop_timeout = 120
wake_whitelist = %s

[time]
sleep_after = %s
minimum_online_time = %s
%s`, lazymcVersion, pubAddr, mcVersion, mcProtocol, srvPort, dataDir, javaCmd, wakeWhitelist, sleepAfter, minOnline, motdBlock.String())

	cfgPath := "/tmp/lazymc.toml"
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		return err
	}

	fmt.Printf("[minimal-mc] Starting lazymc proxy on %s (backend :%s, sleep_after=%ss)...\n", pubAddr, srvPort, sleepAfter)
	cmd := exec.Command(lazymcBin, "-c", cfgPath, "start")
	cmd.Dir = dataDir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Start(); err != nil {
		return err
	}

	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		for range sigs {
			_ = cmd.Process.Signal(syscall.SIGINT)
		}
	}()

	return cmd.Wait()
}

func runJavaDirect(mcVersion, xms, xmx, jvmOpts string) error {
	fmt.Printf("[minimal-mc] Starting Fabric %s directly...\n", mcVersion)
	args := []string{javaBin, "-Xms" + xms, "-Xmx" + xmx}
	args = append(args, strings.Fields(jvmOpts)...)
	args = append(args, "-jar", launcherJar, "nogui")
	return syscall.Exec(javaBin, args, os.Environ())
}

func main() {
	mcVersion := envOr("MC_VERSION", "26.3")
	mcProtocol := envOr("MC_PROTOCOL", "777")
	modList := envOr("MODRINTH_MODS", "fabric-api,lithium,ferrite-core,krypton,servercore")
	xms := envOr("JVM_XMS", "256M")
	xmx := envOr("JVM_XMX", "1280M")
	jvmOpts := envOr("JVM_OPTS", "-XX:+UseCompactObjectHeaders -XX:+UseG1GC -XX:+UseStringDeduplication -XX:+ExitOnOutOfMemoryError -XX:G1ReservePercent=15 -XX:MaxGCPauseMillis=50 -XX:G1PeriodicGCInterval=60000 -XX:MinHeapFreeRatio=15 -XX:MaxHeapFreeRatio=35")

	if err := os.Chdir(dataDir); err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		os.Exit(1)
	}
	if err := requireEULA(); err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		os.Exit(1)
	}
	if err := bootstrapIfNeeded(mcVersion, modList); err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		os.Exit(1)
	}

	var err error
	if strings.EqualFold(envOr("LAZY_ENABLED", "true"), "true") {
		err = runLazymc(mcVersion, mcProtocol, xms, xmx, jvmOpts)
	} else {
		err = runJavaDirect(mcVersion, xms, xmx, jvmOpts)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)
		os.Exit(1)
	}
}
