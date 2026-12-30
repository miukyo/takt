// Command genkubai extracts MIT-licensed line-filled SVG icons from
// github.com/kubai087/kubai-icons/packages/mygo@v0.32.0 into internal/ui/icons/kubai_gen.go.
//
// kubai-icons/packages/mygo@v0.32.0 targets MyGo v0.8.3 UI APIs and does not compile
// directly against MyGo v1.0.0, so this generator decodes its compressed pure-data
// icon scenes using only the Go standard library.
package main

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"go/format"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const kubaiModVersion = "github.com/kubai087/kubai-icons/packages/mygo@v0.32.0"

type iconSpec struct {
	Var     string
	Kubai   string
	Variant string // "fill" or "outline"
}

var specs = []iconSpec{
	{Var: "Home", Kubai: "Home", Variant: "fill"},
	{Var: "Charts", Kubai: "ChartColumnIncreasing", Variant: "fill"},
	{Var: "Moods", Kubai: "LayoutGrid", Variant: "fill"},
	{Var: "Search", Kubai: "Search", Variant: "outline"},
	{Var: "Heart", Kubai: "Heart", Variant: "outline"},
	{Var: "HeartFill", Kubai: "Heart", Variant: "fill"},
	{Var: "Clock", Kubai: "Clock", Variant: "fill"},
	{Var: "Bookmark", Kubai: "Bookmark", Variant: "outline"},
	{Var: "BookmarkFill", Kubai: "Bookmark", Variant: "fill"},
	{Var: "Sidebar", Kubai: "Sidebar", Variant: "outline"},
	{Var: "ChevronLeft", Kubai: "ChevronLeft", Variant: "fill"},
	{Var: "ChevronRight", Kubai: "ChevronRight", Variant: "fill"},
	{Var: "Link", Kubai: "Link", Variant: "fill"},
	{Var: "Refresh", Kubai: "RotateCw", Variant: "fill"},
	{Var: "MoreHoriz", Kubai: "MoreHorizontal", Variant: "fill"},
	{Var: "Close", Kubai: "X", Variant: "fill"},
	{Var: "Trash", Kubai: "Trash", Variant: "fill"},
	{Var: "Play", Kubai: "Play", Variant: "fill"},
	{Var: "Pause", Kubai: "Pause", Variant: "fill"},
	{Var: "Next", Kubai: "FastForward", Variant: "fill"},
	{Var: "Prev", Kubai: "Rewind", Variant: "fill"},
	{Var: "Shuffle", Kubai: "Shuffle", Variant: "fill"},
	{Var: "Repeat", Kubai: "Repeat", Variant: "fill"},
	{Var: "RepeatOne", Kubai: "Repeat1", Variant: "fill"},
	{Var: "Volume", Kubai: "Volume2", Variant: "fill"},
	{Var: "VolumeMute", Kubai: "VolumeX", Variant: "fill"},
	{Var: "Queue", Kubai: "Playlist", Variant: "fill"},
	{Var: "Lyrics", Kubai: "MessageSquareQuote", Variant: "fill"},
	{Var: "MusicNote", Kubai: "Music", Variant: "fill"},
	{Var: "Radio", Kubai: "Radio", Variant: "fill"},
	{Var: "User", Kubai: "User", Variant: "fill"},
	{Var: "LogIn", Kubai: "LogIn", Variant: "fill"},
	{Var: "LogOut", Kubai: "LogOut", Variant: "fill"},
	{Var: "Globe", Kubai: "Globe", Variant: "fill"},
	{Var: "ShieldCheck", Kubai: "ShieldCheck", Variant: "fill"},
	{Var: "Cookie", Kubai: "Cookie", Variant: "fill"},
	{Var: "Plus", Kubai: "Plus", Variant: "fill"},
	{Var: "Pencil", Kubai: "Pencil", Variant: "fill"},
	{Var: "ListPlus", Kubai: "ListPlus", Variant: "fill"},
	{Var: "ArrowUp", Kubai: "ArrowUp", Variant: "fill"},
	{Var: "ArrowDown", Kubai: "ArrowDown", Variant: "fill"},
	{Var: "Check", Kubai: "Check", Variant: "fill"},
	{Var: "Expand", Kubai: "Expand", Variant: "fill"},
	{Var: "ChevronDown", Kubai: "ChevronDown", Variant: "fill"},
	{Var: "Languages", Kubai: "Languages", Variant: "fill"},
	{Var: "ArrowUpDown", Kubai: "ArrowUpDown", Variant: "fill"},
	{Var: "Library", Kubai: "Library", Variant: "fill"},
	{Var: "Album", Kubai: "Album", Variant: "fill"},
	{Var: "Users", Kubai: "Users", Variant: "fill"},
	{Var: "UserPlus", Kubai: "UserPlus", Variant: "fill"},
	{Var: "UserCheck", Kubai: "UserCheck", Variant: "fill"},
	{Var: "Settings", Kubai: "Settings", Variant: "outline"},
	{Var: "Disc", Kubai: "Disc", Variant: "fill"},
	{Var: "Plug", Kubai: "Plug", Variant: "fill"},
	{Var: "ExternalLink", Kubai: "ExternalLink", Variant: "outline"},
	{Var: "Key", Kubai: "Key", Variant: "fill"},
	{Var: "Download", Kubai: "Download", Variant: "fill"},
	{Var: "AudioLines", Kubai: "AudioLines", Variant: "fill"},
	{Var: "GripVertical", Kubai: "GripVertical", Variant: "fill"},
	{Var: "Sliders", Kubai: "SlidersVertical", Variant: "fill"},
	{Var: "AudioOutput", Kubai: "AirplayAudio", Variant: "fill"},
}

type kubaiScene struct {
	SVG   string   `json:"SVG"`
	Ghost []string `json:"Ghost"`
	V     string   `json:"V"`
	G     float64  `json:"G"`
}

var (
	widthSlotRe = regexp.MustCompile(`@sw\{([^;}]+);([^}]+)\}`)
	dashSlotRe  = regexp.MustCompile(`@d\{[^}]*\}`)
	bendSlotRe  = regexp.MustCompile(`@\[[^\]]+\]`)
	layerSlotRe = regexp.MustCompile(`@\{([^}]+)\}`)
)

func main() {
	srcFlag := flag.String("src", "", "path to kubai line/icons_gen.go")
	outFlag := flag.String("out", "kubai_gen.go", "output Go file path")
	flag.Parse()

	srcPath := *srcFlag
	if srcPath == "" {
		var err error
		srcPath, err = locateKubaiLineSource()
		if err != nil {
			fatalf("locate kubai-icons source: %v", err)
		}
	}

	raw, err := os.ReadFile(srcPath)
	if err != nil {
		fatalf("read %s: %v", srcPath, err)
	}
	src := string(raw)

	var buf bytes.Buffer
	fmt.Fprintln(&buf, "// Code generated by tools/genkubai; DO NOT EDIT.")
	fmt.Fprintln(&buf, "// Icons sourced from github.com/kubai087/kubai-icons/packages/mygo@v0.32.0 (MIT License).")
	fmt.Fprintln(&buf)
	fmt.Fprintln(&buf, "package icons")
	fmt.Fprintln(&buf)
	fmt.Fprintln(&buf, "var (")

	for _, sp := range specs {
		blob, err := extractBlob(src, sp.Kubai)
		if err != nil {
			fatalf("extract %s (%s): %v", sp.Var, sp.Kubai, err)
		}
		scenes, err := decodeScenes(blob)
		if err != nil {
			fatalf("decode %s (%s): %v", sp.Var, sp.Kubai, err)
		}
		sc := pickScene(scenes, sp.Variant, 2)
		if sc == nil {
			fatalf("no %q scene found for %s (%s)", sp.Variant, sp.Var, sp.Kubai)
		}
		svg := renderRestSVG(sc, 2)
		fmt.Fprintf(&buf, "\t%s = mustIcon(%s)\n", sp.Var, strconv.Quote(svg))
	}

	fmt.Fprintln(&buf, ")")

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		fatalf("format generated source: %v", err)
	}
	if err := os.WriteFile(*outFlag, formatted, 0o644); err != nil {
		fatalf("write %s: %v", *outFlag, err)
	}
}

func locateKubaiLineSource() (string, error) {
	out, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		return "", fmt.Errorf("go env GOMODCACHE: %w", err)
	}
	modCache := strings.TrimSpace(string(out))
	p := filepath.Join(modCache, "github.com", "kubai087", "kubai-icons", "packages", "mygo@v0.32.0", "line", "icons_gen.go")
	if _, err := os.Stat(p); err == nil {
		return p, nil
	}
	cmd := exec.Command("go", "mod", "download", kubaiModVersion)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("go mod download %s: %w", kubaiModVersion, err)
	}
	if _, err := os.Stat(p); err != nil {
		return "", err
	}
	return p, nil
}

func extractBlob(src, funcName string) (string, error) {
	pattern := fmt.Sprintf("func %s\\(\\) \\*Icon \\{\\s*return flat\\.Load\\([^,]+,\\s*\"[^\"]+\",\\s*`([^`]+)`\\)", regexp.QuoteMeta(funcName))
	re := regexp.MustCompile(pattern)
	m := re.FindStringSubmatch(src)
	if len(m) != 2 {
		return "", fmt.Errorf("function %s not found", funcName)
	}
	cleaned := strings.NewReplacer("\r", "", "\n", "", "\t", "", " ", "").Replace(m[1])
	return cleaned, nil
}

func decodeScenes(blob string) ([]kubaiScene, error) {
	b64 := base64.NewDecoder(base64.StdEncoding, strings.NewReader(blob))
	fr := flate.NewReader(b64)
	defer fr.Close()

	data, err := io.ReadAll(fr)
	if err != nil {
		return nil, err
	}
	var scenes []kubaiScene
	if err := json.Unmarshal(data, &scenes); err != nil {
		return nil, err
	}
	return scenes, nil
}

func pickScene(scenes []kubaiScene, variant string, strokeWidth float64) *kubaiScene {
	find := func(v string) *kubaiScene {
		var best *kubaiScene
		for i := range scenes {
			sc := &scenes[i]
			if sc.V != v {
				continue
			}
			if best == nil || math.Abs(sc.G-strokeWidth) < math.Abs(best.G-strokeWidth) {
				best = sc
			}
		}
		return best
	}
	if sc := find(variant); sc != nil {
		return sc
	}
	if variant != "outline" {
		if sc := find("outline"); sc != nil {
			return sc
		}
	}
	if len(scenes) > 0 {
		return &scenes[0]
	}
	return nil
}

func renderRestSVG(sc *kubaiScene, strokeWidth float64) string {
	ghosts := make(map[string]bool, len(sc.Ghost))
	for _, g := range sc.Ghost {
		ghosts[g] = true
	}

	svg := strings.NewReplacer(
		"@ink", "currentColor",
		"@light", "currentColor",
		"@fill", "currentColor",
		"@badge", "currentColor",
	).Replace(sc.SVG)

	svg = widthSlotRe.ReplaceAllStringFunc(svg, func(slot string) string {
		m := widthSlotRe.FindStringSubmatch(slot)
		a, _ := strconv.ParseFloat(m[1], 64)
		b, _ := strconv.ParseFloat(m[2], 64)
		return formatNum(a*strokeWidth + b)
	})

	svg = layerSlotRe.ReplaceAllStringFunc(svg, func(slot string) string {
		m := layerSlotRe.FindStringSubmatch(slot)
		if ghosts[m[1]] {
			return ` opacity="0"`
		}
		return ""
	})

	svg = dashSlotRe.ReplaceAllString(svg, "")
	svg = bendSlotRe.ReplaceAllString(svg, "")

	return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24" fill="none">` + svg + `</svg>`
}

func formatNum(x float64) string {
	return strconv.FormatFloat(math.Round(x*1000)/1000, 'f', -1, 64)
}

func fatalf(formatStr string, args ...any) {
	fmt.Fprintf(os.Stderr, "genkubai: "+formatStr+"\n", args...)
	os.Exit(1)
}
