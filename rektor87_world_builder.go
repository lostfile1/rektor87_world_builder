// rektor87_world_builder.go
// Standalone 3D .glb + world.toml + world.lua builder aligned with rektor87:
// - Imports existing world.toml ([world], [rules], [audio], [[portals]]) back into the builder
// - Interactive world.toml menu ([M] or [F2]) with multi-portal selector & camera jump
// - Exact 3D ramp wedge mesh in the Raylib viewport matching makeUnitRampWB export
// - CLI -check flag for sanity-checking world directory, .glb, world.toml, and ./props
// - Keeps assets client-side / in the world .glb with zero wire protocol changes.
//
// Build standalone:
//   go build -o rektor87_world_builder ./rektor87_world_builder-v5.go
//   ./rektor87_world_builder -check -outdir ./rektor87_world -world plaza_01
//   ./rektor87_world_builder -outdir ./rektor87_world -world plaza_01

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	rl "github.com/gen2brain/raylib-go/raylib"
)

type wbVec3 struct {
	X, Y, Z float32
}

type wbRGBA struct {
	R, G, B, A float32
}

type wbBrushKind string

const (
	wbBrushBox      wbBrushKind = "box"
	wbBrushDeck     wbBrushKind = "deck"
	wbBrushPillar   wbBrushKind = "pillar"
	wbBrushRamp     wbBrushKind = "ramp"
	wbBrushWall     wbBrushKind = "wall"
	wbBrushPrism    wbBrushKind = "prism"
	wbBrushArch     wbBrushKind = "arch"
	wbBrushStairs   wbBrushKind = "stairs"
	wbBrushCylinder wbBrushKind = "cylinder"
	wbBrushCone     wbBrushKind = "cone"
	wbBrushPyramid  wbBrushKind = "pyramid"
	wbBrushBridge   wbBrushKind = "bridge"
	wbBrushFence    wbBrushKind = "fence"
	wbBrushPlatform wbBrushKind = "platform"
	wbBrushTunnel   wbBrushKind = "tunnel"
	wbBrushDome     wbBrushKind = "dome"
	wbBrushPropGLB  wbBrushKind = "prop_glb"
)

type wbAnchorKind string

const (
	wbAnchorSpawn    wbAnchorKind = "SPAWN"
	wbAnchorPortal   wbAnchorKind = "PORTAL"
	wbAnchorWaypoint wbAnchorKind = "NPC_WAYPOINT"
)

type wbPlacedBrush struct {
	ID        int         `json:"id"`
	Name      string      `json:"name"`
	Kind      wbBrushKind `json:"kind"`
	PropFile    string      `json:"prop_file,omitempty"`
	NoCollide   bool        `json:"no_collide"`
	InteractLua bool        `json:"interact_lua,omitempty"`
	Emissive    bool        `json:"emissive,omitempty"`
	Pos       wbVec3      `json:"pos"`
	RotEuler  wbVec3      `json:"rot_euler"`
	Scale     wbVec3      `json:"scale"`
	Color     wbRGBA      `json:"color"`
}

type wbPlacedAnchor struct {
	ID     int          `json:"id"`
	Kind   wbAnchorKind `json:"kind"`
	Label  string       `json:"label"`
	URL    string       `json:"url,omitempty"`
	Radius float32      `json:"radius,omitempty"`
	Pos    wbVec3       `json:"pos"`
	YawRad float32      `json:"yaw_rad"`
}

type wbWorldSpec struct {
	WorldID       string           `json:"world_id"`
	Title         string           `json:"title"`
	MOTD          string           `json:"motd"`
	EnvFile       string           `json:"env_file"`
	ScriptFile    string           `json:"script_file"`
	PlacementMode string           `json:"placement_mode"`
	RadioURL      string           `json:"radio_url"`
	RadioTitle    string           `json:"radio_title"`
	HorrorMode    bool             `json:"horror_mode"`
	EmitLua       bool             `json:"emit_lua"`
	GridSize      float32          `json:"grid_size"`
	NextID        int              `json:"next_id"`
	Brushes       []wbPlacedBrush  `json:"brushes"`
	Anchors       []wbPlacedAnchor `json:"anchors"`
}

type wbPropAsset struct {
	Name  string
	Path  string
	Model rl.Model
}

type wbMeshData struct {
	Name          string
	Positions     []wbVec3
	Normals       []wbVec3
	Colors        []wbRGBA
	Indices       []uint16
	Position      wbVec3
	RotationEuler wbVec3
	Scale         wbVec3
	Material      int
}

type wbAnchorExport struct {
	Name     string
	Position wbVec3
	YawRad   float32
}

type wbAIProposal struct {
	Summary string             `json:"summary"`
	Brushes []wbPlacedBrush    `json:"brushes"`
	Anchors []wbPlacedAnchor   `json:"anchors"`
}

type wbBuilderApp struct {
	OutDir     string
	PropsDir   string
	SyncEnvGLB bool
	LLMURL     string
	LLMModel   string
	LLMTimeout time.Duration
	Spec       wbWorldSpec
	UndoStack []wbWorldSpec
	RedoStack []wbWorldSpec

	Cam       rl.Camera3D
	Yaw       float32
	Pitch     float32
	MouseLook bool
	NightView bool

	TOMLMenuOpen  bool
	TOMLField     int // 0=Title, 1=MOTD, 2=PlacementMode, 3=HorrorMode, 4=RadioURL, 5=RadioTitle, 6=Spawn, 7=PortalURL
	TOMLPortalIdx int

	Mode        string // "brush", "anchor", "select"
	BrushKind   wbBrushKind
	AnchorKind  wbAnchorKind
	AnchorLabel string
	PortalURL   string
	NoCollide   bool

	GridSnap    bool
	SnapStep    float32
	CursorPos   wbVec3
	CurRotYaw   float32
	CurScale    wbVec3
	PaletteIdx  int
	SelectedObj int
	SelectedAnc int

	Props      []wbPropAsset
	PropIdx    int
	RampModel  rl.Model
	HasRampMod bool
	StatusMsg  string

	HelpOpen    bool
	AIMenuOpen  bool
	AIPrompt    string
	AIBusy      bool
	AIResultCh  chan wbAIResult
}

type wbAIResult struct {
	Proposal wbAIProposal
	Err      error
}

var wbPalette = []wbRGBA{
	{0.10, 0.13, 0.19, 1}, // Plaza deck slate
	{0.15, 0.85, 0.95, 1}, // Rektor87 cyan glow
	{0.95, 0.72, 0.20, 1}, // Gold trim
	{0.88, 0.24, 0.56, 1}, // Synth magenta
	{0.22, 0.82, 0.45, 1}, // Phosphor green
	{0.16, 0.20, 0.28, 1}, // Pillar body
	{0.28, 0.24, 0.44, 1}, // Night indigo
}

var (
	wbUIFont    rl.Font
	wbHasUIFont bool
)

func wbLoadBestUIFont(extraDir string) (rl.Font, bool) {
	candidates := []string{
		filepath.Join(extraDir, "font.ttf"),
		filepath.Join(extraDir, "font.otf"),
		"font.ttf",
		"font.otf",
		"/usr/share/fonts/TTF/Inter-Regular.ttf",
		"/usr/share/fonts/TTF/JetBrainsMono-Regular.ttf",
		"/usr/share/fonts/TTF/DejaVuSans.ttf",
		"/usr/share/fonts/TTF/LiberationSans-Regular.ttf",
		"/usr/share/fonts/noto/NotoSans-Regular.ttf",
		"/usr/share/fonts/Adwaita/AdwaitaSans-Regular.ttf",
		"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
		"/usr/share/fonts/truetype/liberation/LiberationSans-Regular.ttf",
		"/usr/local/share/fonts/dejavu/DejaVuSans.ttf",
		"/usr/local/share/fonts/Liberation/LiberationSans-Regular.ttf",
		"/usr/X11R6/lib/X11/fonts/TTF/DejaVuSans.ttf",
		"C:\\Windows\\Fonts\\segoeui.ttf",
		"C:\\Windows\\Fonts\\consola.ttf",
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			f := rl.LoadFontEx(p, 32, nil, 512)
			if f.BaseSize > 0 && f.Texture.ID > 0 {
				rl.SetTextureFilter(f.Texture, rl.FilterBilinear)
				return f, true
			}
		}
	}
	return rl.GetFontDefault(), false
}

func wbDrawText(text string, x, y, fontSize int32, col rl.Color) {
	if wbHasUIFont {
		rl.DrawTextEx(wbUIFont, text, rl.NewVector2(float32(x), float32(y)), float32(fontSize), 1.0, col)
		return
	}
	rl.DrawText(text, x, y, fontSize, col)
}

func wbMeasureText(text string, fontSize int32) int32 {
	if wbHasUIFont {
		v := rl.MeasureTextEx(wbUIFont, text, float32(fontSize), 1.0)
		return int32(v.X + 0.5)
	}
	return rl.MeasureText(text, fontSize)
}

func main() {
	outDirFlag := flag.String("outdir", ".", "Output directory for exported .glb, world.toml, and world.lua")
	worldFlag := flag.String("world", "plaza_01", "World ID / base name")
	propsDirFlag := flag.String("props", "./props", "Directory containing .glb prop files")
	specFlag := flag.String("spec", "", "Optional path to .spec.json file to load on startup")
	tomlFlag := flag.String("toml", "", "Optional path to world.toml file to import on startup")
	checkFlag := flag.Bool("check", false, "Run sanity checks on world directory/files and exit without opening a window")
	syncEnvFlag := flag.Bool("sync", false, "Also mirror exported GLB to environment.glb in outdir")
	llmURLFlag := flag.String("llm", "http://127.0.0.1:8080/v1/chat/completions", "OpenAI-compatible local llama.cpp endpoint for AI map generation")
	llmModelFlag := flag.String("model", "local", "Model name passed to llama-server")
	llmTimeoutFlag := flag.Int("llm-timeout", 120, "Timeout in seconds for AI map generation requests")
	flag.Parse()

	wID := wbSanitizeID(*worldFlag)
	if wID == "" {
		wID = "plaza_01"
	}
	outDir := strings.TrimSpace(*outDirFlag)
	if outDir == "" {
		outDir = "."
	}
	propsDir := strings.TrimSpace(*propsDirFlag)
	if propsDir == "" {
		propsDir = "./props"
	}

	if *checkFlag {
		os.Exit(runBuilderSanityCheck(outDir, propsDir, wID, strings.TrimSpace(*specFlag), strings.TrimSpace(*tomlFlag)))
	}

	rl.SetConfigFlags(rl.FlagWindowResizable | rl.FlagMsaa4xHint)
	rl.InitWindow(1360, 820, "rektor87 // World Builder (.glb + world.toml)")
	defer rl.CloseWindow()
	wbUIFont, wbHasUIFont = wbLoadBestUIFont(outDir)
	if wbHasUIFont {
		defer rl.UnloadFont(wbUIFont)
	}
	rl.SetTargetFPS(60)

	app := &wbBuilderApp{
		OutDir:     outDir,
		PropsDir:   propsDir,
		SyncEnvGLB: *syncEnvFlag,
		LLMURL:     strings.TrimSpace(*llmURLFlag),
		LLMModel:   strings.TrimSpace(*llmModelFlag),
		LLMTimeout: time.Duration(maxInt(*llmTimeoutFlag, 10)) * time.Second,
		AIPrompt:   "build a cyber plaza with ramps, pillars, and a portal gate",
		AIResultCh: make(chan wbAIResult, 2),
		Spec: wbWorldSpec{
			WorldID:       wID,
			Title:         "Rektor87 Custom Plaza",
			MOTD:          "Welcome to rektor87! Press [F1] for controls or [T] for chat.",
			EnvFile:       "environment.glb",
			ScriptFile:    "world.lua",
			PlacementMode: "ephemeral",
			EmitLua:       true,
			GridSize:      32,
			NextID:        10,
			Anchors: []wbPlacedAnchor{
				{ID: 0, Kind: wbAnchorSpawn, Label: "DEFAULT", Pos: wbVec3{0, 2.0, 10.0}, YawRad: math.Pi},
			},
		},
		Cam: rl.Camera3D{
			Position:   rl.NewVector3(12, 9, 16),
			Target:     rl.NewVector3(0, 1, 0),
			Up:         rl.NewVector3(0, 1, 0),
			Fovy:       65,
			Projection: rl.CameraPerspective,
		},
		Yaw:         -2.45,
		Pitch:       -0.35,
		NightView:   true,
		Mode:        "brush",
		BrushKind:   wbBrushBox,
		AnchorKind:  wbAnchorPortal,
		AnchorLabel: "whitenode45_hub",
		PortalURL:   "whitenode45.ddns.net:7777",
		GridSnap:    true,
		SnapStep:    1.0,
		CurScale:    wbVec3{2, 2, 2},
		PaletteIdx:  1,
		SelectedObj: -1,
		SelectedAnc: -1,
		StatusMsg:   "M/F2: world.toml Menu | Ctrl+I: Import world.toml | 1-6: Brush | F/P/Space/Click: Pop | Enter: Export",
	}

	app.Spec.Brushes = append(app.Spec.Brushes, wbPlacedBrush{
		ID: 1, Name: "plaza_floor", Kind: wbBrushDeck,
		Pos: wbVec3{0, -0.25, 0}, Scale: wbVec3{32, 0.5, 32}, Color: wbPalette[0],
	})

	app.RampModel, app.HasRampMod = buildViewportRampModel()
	defer app.unloadRampModel()

	app.loadProps(app.PropsDir)
	defer app.unloadProps()

	if strings.TrimSpace(*specFlag) != "" {
		app.loadSpecFile(strings.TrimSpace(*specFlag))
	} else {
		autoSpec := filepath.Join(app.OutDir, app.Spec.WorldID+".spec.json")
		if _, err := os.Stat(autoSpec); err == nil {
			app.loadSpecFile(autoSpec)
		}
	}

	if strings.TrimSpace(*tomlFlag) != "" {
		app.importWorldTOML(strings.TrimSpace(*tomlFlag))
	} else {
		autoTOML := filepath.Join(app.OutDir, "world.toml")
		if _, err := os.Stat(autoTOML); err == nil {
			app.importWorldTOML(autoTOML)
		}
	}

	for !rl.WindowShouldClose() {
		dt := rl.GetFrameTime()
		if dt > 0.1 {
			dt = 0.1
		}
		app.pollAIResult()
		app.updateCamera(dt)
		app.updateInput()
		app.updateCursor()

		rl.BeginDrawing()
		if app.NightView {
			rl.ClearBackground(rl.NewColor(10, 14, 22, 255))
		} else {
			rl.ClearBackground(rl.NewColor(20, 26, 38, 255))
		}

		rl.BeginMode3D(app.Cam)
		app.drawGrid()
		app.drawBrushes()
		app.drawWaypointLines()
		app.drawAnchors()
		app.drawGhost()
		rl.EndMode3D()

		app.drawHUD()
		if app.TOMLMenuOpen {
			app.drawTOMLMenu()
		}
		if app.AIMenuOpen {
			app.drawAIMenu()
		}
		rl.EndDrawing()
	}
}

func runBuilderSanityCheck(outDir, propsDir, worldID, specPath, tomlPath string) int {
	errorsFound := 0
	warningsFound := 0

	fmt.Printf("[CHECK] WorldID=%q OutDir=%q PropsDir=%q\n", worldID, outDir, propsDir)

	if st, err := os.Stat(outDir); err != nil || !st.IsDir() {
		fmt.Printf("[WARN] Output directory %q does not exist yet (will be created on export)\n", outDir)
		warningsFound++
	}

	if pEntries, err := os.ReadDir(propsDir); err != nil {
		fmt.Printf("[WARN] Props directory %q not found: %v\n", propsDir, err)
		warningsFound++
	} else {
		glbCnt := 0
		for _, e := range pEntries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".glb") {
				glbCnt++
			}
		}
		fmt.Printf("[OK] Props directory %q readable (%d .glb file(s))\n", propsDir, glbCnt)
	}

	if specPath == "" {
		specPath = filepath.Join(outDir, worldID+".spec.json")
	}
	if raw, err := os.ReadFile(specPath); err == nil {
		var sp wbWorldSpec
		if uErr := json.Unmarshal(raw, &sp); uErr != nil {
			fmt.Printf("[ERR] Invalid spec JSON %q: %v\n", specPath, uErr)
			errorsFound++
		} else {
			fmt.Printf("[OK] Spec %q valid (brushes=%d anchors=%d placement=%s)\n", specPath, len(sp.Brushes), len(sp.Anchors), sp.PlacementMode)
			for _, bObj := range sp.Brushes {
				if bObj.Kind == wbBrushPropGLB && bObj.PropFile != "" {
					if _, sErr := os.Stat(bObj.PropFile); sErr != nil {
						fmt.Printf("[WARN] Brush %q references missing prop file %q\n", bObj.Name, bObj.PropFile)
						warningsFound++
					}
				}
			}
		}
	}

	if tomlPath == "" {
		tomlPath = filepath.Join(outDir, "world.toml")
	}
	if rawT, err := os.ReadFile(tomlPath); err == nil {
		parsed := parseWorldTOMLText(string(rawT))
		fmt.Printf("[OK] world.toml %q parsed (title=%q env=%q portals=%d)\n", tomlPath, parsed.Title, parsed.EnvFile, len(parsed.Portals))
		if parsed.EnvFile != "" {
			envFull := filepath.Join(filepath.Dir(tomlPath), parsed.EnvFile)
			if envBytes, eErr := os.ReadFile(envFull); eErr != nil {
				fmt.Printf("[ERR] Referenced environment %q missing: %v\n", envFull, eErr)
				errorsFound++
			} else if len(envBytes) < 20 || binary.LittleEndian.Uint32(envBytes[0:4]) != 0x46546C67 {
				fmt.Printf("[ERR] Environment %q is not a valid GLB 2.0 binary\n", envFull)
				errorsFound++
			} else {
				sum := sha256.Sum256(envBytes)
				actualSHA := hex.EncodeToString(sum[:])
				if parsed.EnvSHA256 != "" && !strings.EqualFold(parsed.EnvSHA256, actualSHA) {
					fmt.Printf("[ERR] environment_sha256 mismatch in %q (manifest=%s actual=%s)\n", tomlPath, parsed.EnvSHA256[:12], actualSHA[:12])
					errorsFound++
				} else {
					fmt.Printf("[OK] Environment %q valid GLB (%d bytes, sha256=%s)\n", envFull, len(envBytes), actualSHA[:12])
				}
			}
		}
	} else {
		fmt.Printf("[WARN] No world.toml at %q yet\n", tomlPath)
		warningsFound++
	}

	if rawTCheck, errTCheck := os.ReadFile(tomlPath); errTCheck == nil {
		parsedC := parseWorldTOMLText(string(rawTCheck))
		if parsedC.HasSpawn && parsedC.Spawn[1] < 0 {
			fmt.Printf("[WARN] world.spawn Y=%.2f is below ground (Y=0)\n", parsedC.Spawn[1])
			warningsFound++
		}
		for pIdx, pt := range parsedC.Portals {
			if strings.TrimSpace(pt.URL) == "" {
				fmt.Printf("[WARN] Portal #%d (%q) has an empty url\n", pIdx+1, pt.Label)
				warningsFound++
			}
		}
	}

	fmt.Printf("[SUMMARY] errors=%d warnings=%d\n", errorsFound, warningsFound)
	if errorsFound > 0 {
		return 1
	}
	return 0
}

type parsedTOMLData struct {
	Title         string
	MOTD          string
	Spawn         [3]float32
	HasSpawn      bool
	EnvFile       string
	ScriptFile    string
	EnvSHA256     string
	PlacementMode string
	HorrorMode    bool
	RadioURL      string
	RadioTitle    string
	Portals       []wbPlacedAnchor
}

func parseWorldTOMLText(content string) parsedTOMLData {
	out := parsedTOMLData{
		Spawn:         [3]float32{0, 2.0, 10.0},
		EnvFile:       "environment.glb",
		ScriptFile:    "world.lua",
		PlacementMode: "ephemeral",
	}
	section := ""
	var curPortal *wbPlacedAnchor
	flushPortal := func() {
		if curPortal != nil {
			if curPortal.URL != "" || curPortal.Label != "" {
				if curPortal.Radius <= 0 {
					curPortal.Radius = 1.75
				}
				out.Portals = append(out.Portals, *curPortal)
			}
			curPortal = nil
		}
	}

	lines := strings.Split(strings.ReplaceAll(content, "\n", "\n"), "\n")
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[[") && strings.HasSuffix(line, "]]") {
			flushPortal()
			section = strings.TrimSpace(line[2 : len(line)-2])
			if section == "portals" {
				curPortal = &wbPlacedAnchor{Kind: wbAnchorPortal, Radius: 1.75}
			}
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			flushPortal()
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		if idx := strings.IndexByte(val, '#'); idx >= 0 {
			val = strings.TrimSpace(val[:idx])
		}
		unq := strings.Trim(val, `"`)
		bVal, _ := strconv.ParseBool(val)

		switch section {
		case "world":
			switch key {
			case "title":
				out.Title = unq
			case "motd":
				out.MOTD = unq
			case "spawn":
				if vec, ok := parseFloat3Array(val); ok {
					out.Spawn = vec
					out.HasSpawn = true
				}
			}
		case "assets":
			switch key {
			case "environment":
				if unq != "" {
					out.EnvFile = unq
				}
			case "script":
				if unq != "" {
					out.ScriptFile = unq
				}
			case "environment_sha256":
				out.EnvSHA256 = strings.ToLower(unq)
			}
		case "rules":
			switch key {
			case "placement_mode":
				if unq != "" {
					out.PlacementMode = unq
				}
			case "horror_mode":
				out.HorrorMode = bVal
			}
		case "audio":
			switch key {
			case "stream_url":
				out.RadioURL = unq
			case "title":
				out.RadioTitle = unq
			}
		case "portals":
			if curPortal != nil {
				switch key {
				case "name":
					curPortal.Label = unq
				case "url":
					curPortal.URL = unq
				case "pos":
					if vec, ok := parseFloat3Array(val); ok {
						curPortal.Pos = wbVec3{vec[0], vec[1], vec[2]}
					}
				case "radius":
					if f, err := strconv.ParseFloat(val, 32); err == nil && f > 0 {
						curPortal.Radius = float32(f)
					}
				}
			}
		}
	}
	flushPortal()
	return out
}

func parseFloat3Array(raw string) ([3]float32, bool) {
	var res [3]float32
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return res, false
	}
	parts := strings.Split(s[1:len(s)-1], ",")
	if len(parts) != 3 {
		return res, false
	}
	for i := 0; i < 3; i++ {
		v, err := strconv.ParseFloat(strings.TrimSpace(parts[i]), 32)
		if err != nil {
			return res, false
		}
		res[i] = float32(v)
	}
	return res, true
}

func (a *wbBuilderApp) importWorldTOML(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		a.StatusMsg = "TOML import error: " + err.Error()
		return
	}
	parsed := parseWorldTOMLText(string(raw))
	a.pushUndo()
	if parsed.Title != "" {
		a.Spec.Title = parsed.Title
	}
	if parsed.MOTD != "" {
		a.Spec.MOTD = parsed.MOTD
	}
	if parsed.EnvFile != "" {
		a.Spec.EnvFile = parsed.EnvFile
	}
	if parsed.ScriptFile != "" {
		a.Spec.ScriptFile = parsed.ScriptFile
	}
	if parsed.PlacementMode != "" {
		a.Spec.PlacementMode = parsed.PlacementMode
	}
	a.Spec.HorrorMode = parsed.HorrorMode
	a.Spec.RadioURL = parsed.RadioURL
	a.Spec.RadioTitle = parsed.RadioTitle

	if parsed.HasSpawn {
		a.setDefaultSpawn(wbVec3{parsed.Spawn[0], parsed.Spawn[1], parsed.Spawn[2]})
	}

	if len(parsed.Portals) > 0 {
		var kept []wbPlacedAnchor
		for _, anc := range a.Spec.Anchors {
			if anc.Kind != wbAnchorPortal {
				kept = append(kept, anc)
			}
		}
		for _, p := range parsed.Portals {
			p.ID = a.Spec.NextID
			a.Spec.NextID++
			kept = append(kept, p)
		}
		a.Spec.Anchors = kept
		a.TOMLPortalIdx = 0
		a.PortalURL = parsed.Portals[0].URL
	}

	a.StatusMsg = fmt.Sprintf("Imported %s (%d portal(s))", path, len(parsed.Portals))
}

func buildViewportRampModel() (rl.Model, bool) {
	// Wedge sloping from +Z (y=0) to -Z (y=1) matching makeUnitRampWB,
	// loaded via a temporary in-memory/temp .glb so raylib-go uploads VBOs cleanly.
	rampMeshes := []wbMeshData{makeUnitRampWB("viewport_ramp", wbRGBA{1, 1, 1, 1})}
	tmpPath := filepath.Join(os.TempDir(), "rektor87_viewport_ramp.glb")
	if err := writeWorldGLBFile(tmpPath, rampMeshes, nil); err != nil {
		return rl.Model{}, false
	}
	m := rl.LoadModel(tmpPath)
	_ = os.Remove(tmpPath)
	if m.MeshCount <= 0 {
		return rl.Model{}, false
	}
	return m, true
}

func (a *wbBuilderApp) unloadRampModel() {
	if a.HasRampMod && a.RampModel.MeshCount > 0 {
		rl.UnloadModel(a.RampModel)
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func wbSanitizeID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 32 {
		out = out[:32]
	}
	return out
}

func (a *wbBuilderApp) pushUndo() {
	raw, err := json.Marshal(a.Spec)
	if err != nil {
		return
	}
	var cp wbWorldSpec
	if json.Unmarshal(raw, &cp) == nil {
		a.UndoStack = append(a.UndoStack, cp)
		if len(a.UndoStack) > 64 {
			a.UndoStack = a.UndoStack[1:]
		}
		a.RedoStack = nil
	}
}

func (a *wbBuilderApp) undo() {
	if len(a.UndoStack) == 0 {
		a.StatusMsg = "Undo stack empty"
		return
	}
	raw, _ := json.Marshal(a.Spec)
	var cur wbWorldSpec
	_ = json.Unmarshal(raw, &cur)
	a.RedoStack = append(a.RedoStack, cur)
	a.Spec = a.UndoStack[len(a.UndoStack)-1]
	a.UndoStack = a.UndoStack[:len(a.UndoStack)-1]
	a.SelectedObj, a.SelectedAnc = -1, -1
	a.StatusMsg = "Undone"
}

func (a *wbBuilderApp) redo() {
	if len(a.RedoStack) == 0 {
		a.StatusMsg = "Redo stack empty"
		return
	}
	raw, _ := json.Marshal(a.Spec)
	var cur wbWorldSpec
	_ = json.Unmarshal(raw, &cur)
	a.UndoStack = append(a.UndoStack, cur)
	a.Spec = a.RedoStack[len(a.RedoStack)-1]
	a.RedoStack = a.RedoStack[:len(a.RedoStack)-1]
	a.SelectedObj, a.SelectedAnc = -1, -1
	a.StatusMsg = "Redone"
}

func (a *wbBuilderApp) loadProps(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext == ".glb" {
			p := filepath.Join(dir, e.Name())
			m := rl.LoadModel(p)
			a.Props = append(a.Props, wbPropAsset{
				Name:  strings.TrimSuffix(e.Name(), ext),
				Path:  p,
				Model: m,
			})
		}
	}
}

func (a *wbBuilderApp) findProp(path string) *wbPropAsset {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	for i := range a.Props {
		if a.Props[i].Path == path || filepath.Base(a.Props[i].Path) == filepath.Base(path) {
			return &a.Props[i]
		}
	}
	return nil
}

func (a *wbBuilderApp) unloadProps() {
	for _, p := range a.Props {
		if p.Model.MeshCount > 0 {
			rl.UnloadModel(p.Model)
		}
	}
}

func (a *wbBuilderApp) saveSpecFile(path string) error {
	_ = os.MkdirAll(filepath.Dir(path), 0755)
	raw, err := json.MarshalIndent(a.Spec, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0644)
}

func (a *wbBuilderApp) loadSpecFile(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		a.StatusMsg = "Load error: " + err.Error()
		return
	}
	var loaded wbWorldSpec
	if err := json.Unmarshal(raw, &loaded); err != nil {
		a.StatusMsg = "Invalid spec JSON: " + err.Error()
		return
	}
	if loaded.WorldID == "" {
		loaded.WorldID = "plaza_01"
	}
	if loaded.EnvFile == "" {
		loaded.EnvFile = "environment.glb"
	}
	if loaded.ScriptFile == "" {
		loaded.ScriptFile = "world.lua"
	}
	if loaded.PlacementMode == "" {
		loaded.PlacementMode = "ephemeral"
	}
	if loaded.GridSize <= 0 {
		loaded.GridSize = 32
	}
	if loaded.NextID < 10 {
		loaded.NextID = 10 + len(loaded.Brushes) + len(loaded.Anchors)
	}
	a.pushUndo()
	a.Spec = loaded
	a.SelectedObj, a.SelectedAnc = -1, -1
	a.StatusMsg = "Loaded spec -> " + path
}

func (a *wbBuilderApp) updateCamera(dt float32) {
	if a.TOMLMenuOpen || a.AIMenuOpen {
		return
	}
	if rl.IsMouseButtonPressed(rl.MouseButtonRight) {
		a.MouseLook = !a.MouseLook
		if a.MouseLook {
			rl.DisableCursor()
		} else {
			rl.EnableCursor()
		}
	}
	if a.MouseLook {
		delta := rl.GetMouseDelta()
		a.Yaw -= delta.X * 0.003
		a.Pitch = clampF32(a.Pitch-delta.Y*0.003, -1.52, 1.52)
	}
	turn := float32(1.8) * dt
	if rl.IsKeyDown(rl.KeyLeft) {
		a.Yaw += turn
	}
	if rl.IsKeyDown(rl.KeyRight) {
		a.Yaw -= turn
	}
	if rl.IsKeyDown(rl.KeyUp) {
		a.Pitch = clampF32(a.Pitch+turn, -1.52, 1.52)
	}
	if rl.IsKeyDown(rl.KeyDown) {
		a.Pitch = clampF32(a.Pitch-turn, -1.52, 1.52)
	}

	fwd := rl.NewVector3(
		float32(math.Cos(float64(a.Pitch))*math.Sin(float64(a.Yaw))),
		float32(math.Sin(float64(a.Pitch))),
		float32(math.Cos(float64(a.Pitch))*math.Cos(float64(a.Yaw))),
	)
	right := rl.Vector3Normalize(rl.Vector3CrossProduct(fwd, a.Cam.Up))

	spd := float32(11.0) * dt
	if rl.IsKeyDown(rl.KeyLeftShift) {
		spd *= 2.0
	}
	if rl.IsKeyDown(rl.KeyW) {
		a.Cam.Position = rl.Vector3Add(a.Cam.Position, rl.Vector3Scale(fwd, spd))
	}
	if rl.IsKeyDown(rl.KeyS) {
		a.Cam.Position = rl.Vector3Subtract(a.Cam.Position, rl.Vector3Scale(fwd, spd))
	}
	if rl.IsKeyDown(rl.KeyD) {
		a.Cam.Position = rl.Vector3Add(a.Cam.Position, rl.Vector3Scale(right, spd))
	}
	if rl.IsKeyDown(rl.KeyA) {
		a.Cam.Position = rl.Vector3Subtract(a.Cam.Position, rl.Vector3Scale(right, spd))
	}
	if rl.IsKeyDown(rl.KeyE) {
		a.Cam.Position.Y += spd
	}
	if rl.IsKeyDown(rl.KeyQ) {
		a.Cam.Position.Y -= spd
	}
	a.Cam.Target = rl.Vector3Add(a.Cam.Position, fwd)
}

func (a *wbBuilderApp) updateCursor() {
	fwd := rl.Vector3Normalize(rl.Vector3Subtract(a.Cam.Target, a.Cam.Position))
	dist := float32(8.0)
	if math.Abs(float64(fwd.Y)) > 0.05 {
		t := -a.Cam.Position.Y / fwd.Y
		if t > 1.0 && t < 35.0 {
			dist = t
		}
	}
	hit := rl.Vector3Add(a.Cam.Position, rl.Vector3Scale(fwd, dist))
	pos := wbVec3{hit.X, hit.Y, hit.Z}
	if a.GridSnap && a.SnapStep > 0 {
		step := float64(a.SnapStep)
		pos.X = float32(math.Round(float64(pos.X)/step)) * a.SnapStep
		pos.Y = float32(math.Round(float64(pos.Y)/step)) * a.SnapStep
		pos.Z = float32(math.Round(float64(pos.Z)/step)) * a.SnapStep
	}
	if pos.Y < 0 {
		pos.Y = 0
	}
	a.CursorPos = pos
}

func (a *wbBuilderApp) getDefaultSpawn() wbVec3 {
	for _, anc := range a.Spec.Anchors {
		if anc.Kind == wbAnchorSpawn && strings.EqualFold(anc.Label, "DEFAULT") {
			return anc.Pos
		}
	}
	for _, anc := range a.Spec.Anchors {
		if anc.Kind == wbAnchorSpawn {
			return anc.Pos
		}
	}
	return wbVec3{0, 2.0, 10.0}
}

func (a *wbBuilderApp) setDefaultSpawn(p wbVec3) {
	a.pushUndo()
	for i := range a.Spec.Anchors {
		if a.Spec.Anchors[i].Kind == wbAnchorSpawn && strings.EqualFold(a.Spec.Anchors[i].Label, "DEFAULT") {
			a.Spec.Anchors[i].Pos = p
			a.Spec.Anchors[i].YawRad = a.CurRotYaw
			a.SelectedAnc = i
			a.SelectedObj = -1
			return
		}
	}
	a.Spec.Anchors = append(a.Spec.Anchors, wbPlacedAnchor{
		ID: a.Spec.NextID, Kind: wbAnchorSpawn, Label: "DEFAULT", Pos: p, YawRad: a.CurRotYaw,
	})
	a.Spec.NextID++
	a.SelectedAnc = len(a.Spec.Anchors) - 1
	a.SelectedObj = -1
}

func (a *wbBuilderApp) currentPortalIndex() (int, bool) {
	pIdxs := a.portalIndices()
	if len(pIdxs) == 0 {
		a.TOMLPortalIdx = 0
		return -1, false
	}
	if a.TOMLPortalIdx < 0 {
		a.TOMLPortalIdx = 0
	}
	if a.TOMLPortalIdx >= len(pIdxs) {
		a.TOMLPortalIdx = a.TOMLPortalIdx % len(pIdxs)
	}
	return pIdxs[a.TOMLPortalIdx], true
}

func (a *wbBuilderApp) portalIndices() []int {
	var idxs []int
	for i, anc := range a.Spec.Anchors {
		if anc.Kind == wbAnchorPortal {
			idxs = append(idxs, i)
		}
	}
	return idxs
}

func (a *wbBuilderApp) jumpCameraToAnchor(anc wbPlacedAnchor) {
	fwd := rl.Vector3Normalize(rl.Vector3Subtract(a.Cam.Target, a.Cam.Position))
	a.Cam.Position = rl.NewVector3(anc.Pos.X+4.5, anc.Pos.Y+3.5, anc.Pos.Z+5.5)
	a.Cam.Target = rl.Vector3Add(a.Cam.Position, fwd)
}

func (a *wbBuilderApp) activeTOMLTextPtr() *string {
	switch a.TOMLField {
	case 0:
		return &a.Spec.Title
	case 1:
		return &a.Spec.MOTD
	case 4:
		return &a.Spec.RadioURL
	case 5:
		return &a.Spec.RadioTitle
	case 7:
		if idx, ok := a.currentPortalIndex(); ok {
			return &a.Spec.Anchors[idx].URL
		}
		return &a.PortalURL
	default:
		return nil
	}
}

func (a *wbBuilderApp) handleTOMLMenuInput() {
	if rl.IsKeyPressed(rl.KeyEscape) || rl.IsKeyPressed(rl.KeyM) || rl.IsKeyPressed(rl.KeyF2) {
		a.TOMLMenuOpen = false
		a.StatusMsg = "Closed world.toml menu"
		return
	}
	if rl.IsKeyPressed(rl.KeyUp) {
		a.TOMLField = (a.TOMLField + 7) % 8
	}
	if rl.IsKeyPressed(rl.KeyDown) {
		a.TOMLField = (a.TOMLField + 1) % 8
	}

	if a.TOMLField == 2 && (rl.IsKeyPressed(rl.KeyLeft) || rl.IsKeyPressed(rl.KeyRight) || rl.IsKeyPressed(rl.KeySpace)) {
		modes := []string{"ephemeral", "persistent", "admin_only", "forbid"}
		cur := 0
		for i, m := range modes {
			if m == a.Spec.PlacementMode {
				cur = i
				break
			}
		}
		if rl.IsKeyPressed(rl.KeyLeft) {
			a.Spec.PlacementMode = modes[(cur+len(modes)-1)%len(modes)]
		} else {
			a.Spec.PlacementMode = modes[(cur+1)%len(modes)]
		}
		return
	}

	if a.TOMLField == 3 && (rl.IsKeyPressed(rl.KeyLeft) || rl.IsKeyPressed(rl.KeyRight) || rl.IsKeyPressed(rl.KeySpace)) {
		a.Spec.HorrorMode = !a.Spec.HorrorMode
		a.NightView = a.Spec.HorrorMode || a.NightView
		return
	}

	if a.TOMLField == 6 && (rl.IsKeyPressed(rl.KeySpace) || rl.IsKeyPressed(rl.KeyG)) {
		a.setDefaultSpawn(a.CursorPos)
		a.StatusMsg = fmt.Sprintf("Set spawn to (%.1f, %.1f, %.1f)", a.CursorPos.X, a.CursorPos.Y, a.CursorPos.Z)
		return
	}

	if a.TOMLField == 7 {
		if curIdx, ok := a.currentPortalIndex(); ok {
			pIdxs := a.portalIndices()
			if rl.IsKeyPressed(rl.KeyDelete) {
				a.pushUndo()
				remLbl := a.Spec.Anchors[curIdx].Label
				a.Spec.Anchors = append(a.Spec.Anchors[:curIdx], a.Spec.Anchors[curIdx+1:]...)
				if a.TOMLPortalIdx > 0 {
					a.TOMLPortalIdx--
				}
				a.StatusMsg = "Deleted portal " + remLbl
				return
			}
			if rl.IsKeyPressed(rl.KeyLeft) {
				a.TOMLPortalIdx = (a.TOMLPortalIdx + len(pIdxs) - 1) % len(pIdxs)
				a.jumpCameraToAnchor(a.Spec.Anchors[pIdxs[a.TOMLPortalIdx]])
				return
			}
			if rl.IsKeyPressed(rl.KeyRight) {
				a.TOMLPortalIdx = (a.TOMLPortalIdx + 1) % len(pIdxs)
				a.jumpCameraToAnchor(a.Spec.Anchors[pIdxs[a.TOMLPortalIdx]])
				return
			}
			if rl.IsKeyPressed(rl.KeyMinus) || rl.IsKeyPressed(rl.KeyKpSubtract) {
				a.pushUndo()
				r := a.Spec.Anchors[curIdx].Radius - 0.25
				if r < 0.5 {
					r = 0.5
				}
				a.Spec.Anchors[curIdx].Radius = r
				a.StatusMsg = fmt.Sprintf("Portal radius -> %.2f", r)
				return
			}
			if rl.IsKeyPressed(rl.KeyEqual) || rl.IsKeyPressed(rl.KeyKpAdd) {
				a.pushUndo()
				r := a.Spec.Anchors[curIdx].Radius + 0.25
				if r > 12.0 {
					r = 12.0
				}
				a.Spec.Anchors[curIdx].Radius = r
				a.StatusMsg = fmt.Sprintf("Portal radius -> %.2f", r)
				return
			}
			if rl.IsKeyPressed(rl.KeyBackspace) == false && rl.IsKeyPressed(rl.KeyTab) {
				presetNames := []string{"hub", "plaza", "arena", "outpost", "haunted"}
				curLbl := a.Spec.Anchors[curIdx].Label
				nextN := presetNames[0]
				for i, pn := range presetNames {
					if strings.EqualFold(pn, curLbl) {
						nextN = presetNames[(i+1)%len(presetNames)]
						break
					}
				}
				a.pushUndo()
				a.Spec.Anchors[curIdx].Label = nextN
				a.StatusMsg = "Portal name -> " + nextN
				return
			}
		}
	}

	if ptr := a.activeTOMLTextPtr(); ptr != nil {
		tomlMod := rl.IsKeyDown(rl.KeyLeftControl) || rl.IsKeyDown(rl.KeyRightControl) || rl.IsKeyDown(rl.KeyLeftAlt) || rl.IsKeyDown(rl.KeyRightAlt)
		for {
			ch := rl.GetCharPressed()
			if ch == 0 {
				break
			}
			if !tomlMod && ch >= 32 && ch <= 126 && ch != '"' {
				*ptr += string(rune(ch))
			}
		}
		if (rl.IsKeyPressed(rl.KeyBackspace) || rl.IsKeyPressedRepeat(rl.KeyBackspace)) && len(*ptr) > 0 {
			*ptr = (*ptr)[:len(*ptr)-1]
		}
	}

	if rl.IsKeyPressed(rl.KeyEnter) {
		if err := a.exportAll(); err != nil {
			a.StatusMsg = "Save/export error: " + err.Error()
		} else {
			a.StatusMsg = "Saved world.toml + .glb to " + a.OutDir
		}
	}
}

func (a *wbBuilderApp) handleHUDClick() bool {
	if a.MouseLook || !rl.IsMouseButtonPressed(rl.MouseButtonLeft) {
		return false
	}
	mp := rl.GetMousePosition()
	mx, my := int32(mp.X), int32(mp.Y)
	sw, sh := int32(rl.GetScreenWidth()), int32(rl.GetScreenHeight())

	// Top-left HUD card clickable mode tabs & action buttons
	if mx >= 12 && mx <= 540 && my >= 12 && my <= 168 {
		// Mode tabs row (y: 44..68)
		if my >= 44 && my <= 68 {
			if mx >= 20 && mx <= 108 {
				a.Mode = "brush"
				a.StatusMsg = "Mode -> BRUSH"
				return true
			}
			if mx >= 114 && mx <= 208 {
				a.Mode = "anchor"
				a.StatusMsg = "Mode -> ANCHOR"
				return true
			}
			if mx >= 214 && mx <= 304 {
				a.Mode = "select"
				a.StatusMsg = "Mode -> SELECT (click brush or anchor)"
				return true
			}
			if mx >= 320 && mx <= 426 {
				a.setDefaultSpawn(a.CursorPos)
				sp := a.getDefaultSpawn()
				a.StatusMsg = fmt.Sprintf("Set DEFAULT SPAWN -> (%.1f, %.1f, %.1f)", sp.X, sp.Y, sp.Z)
				return true
			}
			if mx >= 432 && mx <= 532 {
				a.placeOrMovePortalAtCursor()
				return true
			}
		}
		return true
	}

	// Palette swatches (x: 556..556+7*30, y: 12..40)
	for i := range wbPalette {
		sx := int32(556 + i*30)
		if mx >= sx && mx <= sx+24 && my >= 12 && my <= 38 {
			a.PaletteIdx = i
			if a.SelectedObj >= 0 && a.SelectedObj < len(a.Spec.Brushes) {
				a.pushUndo()
				a.Spec.Brushes[a.SelectedObj].Color = wbPalette[a.PaletteIdx]
			}
			a.StatusMsg = fmt.Sprintf("Palette swatch -> %d", i+1)
			return true
		}
	}

	// Top-right Inspector card click shield
	if (a.SelectedObj >= 0 || a.SelectedAnc >= 0) && mx >= sw-332 && mx <= sw-12 && my >= 12 && my <= 162 {
		return true
	}

	// Bottom status bar click shield
	if my >= sh-38 {
		return true
	}
	return false
}

func (a *wbBuilderApp) placeOrMovePortalAtCursor() {
	if a.SelectedAnc >= 0 && a.SelectedAnc < len(a.Spec.Anchors) && a.Spec.Anchors[a.SelectedAnc].Kind == wbAnchorPortal {
		a.pushUndo()
		a.Spec.Anchors[a.SelectedAnc].Pos = a.CursorPos
		a.Spec.Anchors[a.SelectedAnc].YawRad = a.CurRotYaw
		anc := a.Spec.Anchors[a.SelectedAnc]
		a.StatusMsg = fmt.Sprintf("Moved PORTAL:%s -> (%.1f, %.1f, %.1f)", anc.Label, anc.Pos.X, anc.Pos.Y, anc.Pos.Z)
		return
	}
	a.pushUndo()
	id := a.Spec.NextID
	a.Spec.NextID++
	lbl := fmt.Sprintf("portal_%d", id)
	urlVal := strings.TrimSpace(a.PortalURL)
	if urlVal == "" {
		urlVal = "127.0.0.1:7777"
	}
	anc := wbPlacedAnchor{
		ID: id, Kind: wbAnchorPortal, Label: lbl,
		URL: urlVal, Radius: 1.75,
		Pos: a.CursorPos, YawRad: a.CurRotYaw,
	}
	a.Spec.Anchors = append(a.Spec.Anchors, anc)
	a.SelectedAnc = len(a.Spec.Anchors) - 1
	a.SelectedObj = -1
	a.StatusMsg = fmt.Sprintf("Placed PORTAL:%s -> %s at (%.1f, %.1f, %.1f)", anc.Label, anc.URL, anc.Pos.X, anc.Pos.Y, anc.Pos.Z)
}

func (a *wbBuilderApp) moveSelectedToCursor() {
	if a.SelectedObj >= 0 && a.SelectedObj < len(a.Spec.Brushes) {
		a.pushUndo()
		a.Spec.Brushes[a.SelectedObj].Pos = a.CursorPos
		bObj := a.Spec.Brushes[a.SelectedObj]
		a.StatusMsg = fmt.Sprintf("Moved %s -> (%.1f, %.1f, %.1f)", bObj.Name, bObj.Pos.X, bObj.Pos.Y, bObj.Pos.Z)
		return
	}
	if a.SelectedAnc >= 0 && a.SelectedAnc < len(a.Spec.Anchors) {
		a.pushUndo()
		a.Spec.Anchors[a.SelectedAnc].Pos = a.CursorPos
		anc := a.Spec.Anchors[a.SelectedAnc]
		a.StatusMsg = fmt.Sprintf("Moved %s:%s -> (%.1f, %.1f, %.1f)", anc.Kind, anc.Label, anc.Pos.X, anc.Pos.Y, anc.Pos.Z)
		return
	}
	a.StatusMsg = "Nothing selected to move (Middle-Click or Select mode first)"
}

func (a *wbBuilderApp) updateInput() {
	if a.AIMenuOpen {
		a.handleAIMenuInput()
		return
	}

	if a.HelpOpen {
		if rl.IsKeyPressed(rl.KeyF1) || rl.IsKeyPressed(rl.KeyEscape) {
			a.HelpOpen = false
		}
		return
	}

	if !a.TOMLMenuOpen && rl.IsKeyPressed(rl.KeyF1) {
		a.HelpOpen = true
		if a.MouseLook {
			a.MouseLook = false
			rl.EnableCursor()
		}
		return
	}

	if !a.TOMLMenuOpen && (rl.IsKeyPressed(rl.KeyT) || rl.IsKeyPressed(rl.KeyF3)) {
		a.AIMenuOpen = true
		if a.MouseLook {
			a.MouseLook = false
			rl.EnableCursor()
		}
		for rl.GetCharPressed() != 0 {
		}
		a.StatusMsg = "AI Map Agent open (Type prompt, Enter: Generate at cursor, Esc: Close)"
		return
	}

	if !a.TOMLMenuOpen && (rl.IsKeyPressed(rl.KeyM) || rl.IsKeyPressed(rl.KeyF2)) {
		a.TOMLMenuOpen = true
		if a.MouseLook {
			a.MouseLook = false
			rl.EnableCursor()
		}
		for rl.GetCharPressed() != 0 {
		}
		a.StatusMsg = "world.toml menu open (Up/Down field, Left/Right cycle/portal, type text, Enter save, Esc close)"
		return
	}

	if a.TOMLMenuOpen {
		a.handleTOMLMenuInput()
		return
	}

	if a.handleHUDClick() {
		return
	}

	ctrl := rl.IsKeyDown(rl.KeyLeftControl) || rl.IsKeyDown(rl.KeyRightControl)
	shift := rl.IsKeyDown(rl.KeyLeftShift) || rl.IsKeyDown(rl.KeyRightShift)

	if ctrl && rl.IsKeyPressed(rl.KeyZ) {
		a.undo()
		return
	}
	if !ctrl && rl.IsKeyPressed(rl.KeyZ) {
		a.moveSelectedToCursor()
		return
	}
	if ctrl && rl.IsKeyPressed(rl.KeyY) {
		a.redo()
		return
	}
	if ctrl && rl.IsKeyPressed(rl.KeyD) {
		a.duplicateSelected()
		return
	}
	if ctrl && rl.IsKeyPressed(rl.KeyOne) {
		a.popPresetDeck()
		return
	}
	if ctrl && rl.IsKeyPressed(rl.KeyTwo) {
		a.popPresetPortalArch()
		return
	}
	if ctrl && rl.IsKeyPressed(rl.KeyThree) {
		a.popPresetRampCover()
		return
	}
	if ctrl && rl.IsKeyPressed(rl.KeyFour) {
		a.popPresetWaypointLoop()
		return
	}
	if ctrl && rl.IsKeyPressed(rl.KeyFive) {
		a.popStampPillarRow()
		return
	}
	if ctrl && rl.IsKeyPressed(rl.KeySix) {
		a.popStampFencePerimeter()
		return
	}
	if ctrl && rl.IsKeyPressed(rl.KeySeven) {
		a.popStampWaypointRing()
		return
	}
	if rl.IsKeyPressed(rl.KeyF4) {
		if a.SelectedObj >= 0 && a.SelectedObj < len(a.Spec.Brushes) {
			a.pushUndo()
			bObj := &a.Spec.Brushes[a.SelectedObj]
			bObj.Emissive = !bObj.Emissive
			a.StatusMsg = fmt.Sprintf("Emissive Glow (%s) -> %v", bObj.Name, bObj.Emissive)
		} else {
			a.StatusMsg = "Select a brush first to toggle Emissive Glow (F4)"
		}
		return
	}
	if ctrl && rl.IsKeyPressed(rl.KeyS) {
		specPath := filepath.Join(a.OutDir, a.Spec.WorldID+".spec.json")
		if err := a.saveSpecFile(specPath); err == nil {
			_ = a.writeWorldTOML(a.Spec.EnvFile)
			a.StatusMsg = "Saved " + specPath + " + world.toml"
		}
		return
	}
	if ctrl && rl.IsKeyPressed(rl.KeyL) {
		a.loadSpecFile(filepath.Join(a.OutDir, a.Spec.WorldID+".spec.json"))
		return
	}
	if ctrl && rl.IsKeyPressed(rl.KeyI) {
		a.importWorldTOML(filepath.Join(a.OutDir, "world.toml"))
		return
	}

	// F5: Set/move DEFAULT SPAWN to 3D cursor | F6: Place or move selected PORTAL at 3D cursor
	if rl.IsKeyPressed(rl.KeyF5) {
		a.setDefaultSpawn(a.CursorPos)
		sp := a.getDefaultSpawn()
		a.StatusMsg = fmt.Sprintf("DEFAULT SPAWN -> (%.1f, %.1f, %.1f)", sp.X, sp.Y, sp.Z)
		return
	}
	if rl.IsKeyPressed(rl.KeyF6) {
		a.placeOrMovePortalAtCursor()
		return
	}

	if rl.IsKeyPressed(rl.KeyTab) {
		switch a.Mode {
		case "brush":
			a.Mode = "anchor"
		case "anchor":
			a.Mode = "select"
		default:
			a.Mode = "brush"
		}
		a.StatusMsg = "Mode -> " + strings.ToUpper(a.Mode)
	}

	if rl.IsKeyPressed(rl.KeyV) && a.Mode == "brush" {
		allBrushes := []wbBrushKind{
			wbBrushBox, wbBrushDeck, wbBrushPillar, wbBrushRamp, wbBrushWall,
			wbBrushPrism, wbBrushArch, wbBrushStairs, wbBrushCylinder, wbBrushCone,
			wbBrushPyramid, wbBrushBridge, wbBrushFence, wbBrushPlatform, wbBrushTunnel,
			wbBrushDome, wbBrushPropGLB,
		}
		nextIdx := 0
		for idx, kb := range allBrushes {
			if kb == a.BrushKind {
				nextIdx = (idx + 1) % len(allBrushes)
				break
			}
		}
		a.BrushKind = allBrushes[nextIdx]
		if a.BrushKind == wbBrushPropGLB && len(a.Props) > 0 {
			a.PropIdx = (a.PropIdx + 1) % len(a.Props)
			a.StatusMsg = "Prop -> " + a.Props[a.PropIdx].Name
		} else {
			a.StatusMsg = fmt.Sprintf("Brush [%d/%d] -> %s", nextIdx+1, len(allBrushes), a.BrushKind)
		}
	}

	if rl.IsKeyPressed(rl.KeyH) {
		a.NightView = !a.NightView
		a.StatusMsg = fmt.Sprintf("Night preview -> %v", a.NightView)
	}
	if rl.IsKeyPressed(rl.KeyG) {
		a.GridSnap = !a.GridSnap
		a.StatusMsg = fmt.Sprintf("Grid snap -> %v", a.GridSnap)
	}
	if rl.IsKeyPressed(rl.KeyB) {
		steps := []float32{0.25, 0.5, 1.0, 2.0}
		for i, st := range steps {
			if math.Abs(float64(st-a.SnapStep)) < 0.01 {
				a.SnapStep = steps[(i+1)%len(steps)]
				break
			}
		}
		a.StatusMsg = fmt.Sprintf("Grid step -> %.2f", a.SnapStep)
	}
	if rl.IsKeyPressed(rl.KeyC) {
		a.PaletteIdx = (a.PaletteIdx + 1) % len(wbPalette)
		if a.SelectedObj >= 0 && a.SelectedObj < len(a.Spec.Brushes) {
			a.pushUndo()
			a.Spec.Brushes[a.SelectedObj].Color = wbPalette[a.PaletteIdx]
		}
		a.StatusMsg = fmt.Sprintf("Palette swatch -> %d", a.PaletteIdx+1)
	}
	if rl.IsKeyPressed(rl.KeyN) {
		a.NoCollide = !a.NoCollide
		if a.SelectedObj >= 0 && a.SelectedObj < len(a.Spec.Brushes) {
			a.pushUndo()
			a.Spec.Brushes[a.SelectedObj].NoCollide = a.NoCollide
		}
		a.StatusMsg = fmt.Sprintf("NoCollide -> %v", a.NoCollide)
	}
	if !ctrl && rl.IsKeyPressed(rl.KeyY) {
		if a.SelectedObj >= 0 && a.SelectedObj < len(a.Spec.Brushes) {
			a.pushUndo()
			bObj := &a.Spec.Brushes[a.SelectedObj]
			bObj.InteractLua = !bObj.InteractLua
			a.StatusMsg = fmt.Sprintf("InteractLua (%s) -> %v", bObj.Name, bObj.InteractLua)
		} else {
			a.StatusMsg = "Select a brush first to toggle InteractLua (Y)"
		}
	}
	if rl.IsKeyPressed(rl.KeyF9) {
		a.launchLocalTestWorld()
	}
	if rl.IsKeyPressed(rl.KeyR) {
		a.CurRotYaw += math.Pi / 4
		if a.SelectedObj >= 0 && a.SelectedObj < len(a.Spec.Brushes) {
			a.pushUndo()
			a.Spec.Brushes[a.SelectedObj].RotEuler.Y = a.CurRotYaw
		} else if a.SelectedAnc >= 0 && a.SelectedAnc < len(a.Spec.Anchors) {
			a.pushUndo()
			a.Spec.Anchors[a.SelectedAnc].YawRad = a.CurRotYaw
		}
	}
	a.handleScaleShortcuts()
	if rl.IsKeyPressed(rl.KeyEnd) {
		if a.SelectedObj >= 0 && a.SelectedObj < len(a.Spec.Brushes) {
			a.pushUndo()
			a.Spec.Brushes[a.SelectedObj].Pos.Y = 0
			a.StatusMsg = "Grounded selected brush to Y=0"
		} else if a.SelectedAnc >= 0 && a.SelectedAnc < len(a.Spec.Anchors) {
			a.pushUndo()
			a.Spec.Anchors[a.SelectedAnc].Pos.Y = 0
			a.StatusMsg = "Grounded selected anchor to Y=0"
		}
	}

	a.nudgeSelected()

	if rl.IsKeyPressed(rl.KeyZero) && a.Mode != "anchor" {
		a.BrushKind = wbBrushPropGLB
		if len(a.Props) > 0 {
			a.PropIdx = (a.PropIdx + 1) % len(a.Props)
			a.StatusMsg = "Prop -> " + a.Props[a.PropIdx].Name
		} else {
			a.StatusMsg = "Brush -> prop_glb (no ./props .glb loaded)"
		}
	}

	keys := []int32{rl.KeyOne, rl.KeyTwo, rl.KeyThree, rl.KeyFour, rl.KeyFive, rl.KeySix, rl.KeySeven, rl.KeyEight, rl.KeyNine}
	for idx, k := range keys {
		if rl.IsKeyPressed(k) {
			if a.Mode == "anchor" {
				ak := []wbAnchorKind{wbAnchorSpawn, wbAnchorPortal, wbAnchorWaypoint}
				if idx < len(ak) {
					a.AnchorKind = ak[idx]
					a.StatusMsg = "Anchor -> " + string(a.AnchorKind)
				}
			} else {
				bk := []wbBrushKind{
					wbBrushBox, wbBrushDeck, wbBrushPillar, wbBrushRamp, wbBrushWall,
					wbBrushPrism, wbBrushArch, wbBrushStairs, wbBrushPropGLB,
				}
				if idx < len(bk) {
					a.BrushKind = bk[idx]
					if a.BrushKind == wbBrushPropGLB && len(a.Props) > 0 {
						a.PropIdx = (a.PropIdx + 1) % len(a.Props)
						a.StatusMsg = "Prop -> " + a.Props[a.PropIdx].Name
					} else {
						a.StatusMsg = "Brush -> " + string(a.BrushKind)
					}
				}
			}
		}
	}

	// Middle-click or Shift+Left-click selects nearest brush or anchor from any mode
	if rl.IsMouseButtonPressed(rl.MouseButtonMiddle) || (!a.MouseLook && shift && rl.IsMouseButtonPressed(rl.MouseButtonLeft)) {
		a.selectNearest()
		return
	}

	if rl.IsKeyPressed(rl.KeyF) || rl.IsKeyPressed(rl.KeyP) || rl.IsKeyPressed(rl.KeySpace) || (!a.MouseLook && rl.IsMouseButtonPressed(rl.MouseButtonLeft)) {
		switch a.Mode {
		case "anchor":
			a.placeAnchor()
		case "brush":
			a.placeBrush()
		case "select":
			a.selectNearest()
		}
	}

	if rl.IsKeyPressed(rl.KeyX) || rl.IsKeyPressed(rl.KeyBackspace) || rl.IsKeyPressed(rl.KeyDelete) {
		a.deleteSelected()
	}

	if rl.IsKeyPressed(rl.KeyEnter) {
		if err := a.exportAll(); err != nil {
			a.StatusMsg = "Export error: " + err.Error()
		} else {
			a.StatusMsg = fmt.Sprintf("Exported %s + world.toml -> %s", a.Spec.EnvFile, a.OutDir)
		}
	}
}

func clampAxisScale(v float32) float32 {
	if v < 0.25 {
		return 0.25
	}
	if v > 64.0 {
		return 64.0
	}
	return v
}

func (a *wbBuilderApp) adjustSelectedOrCursorScale(dx, dy, dz, mult float32, label string) {
	hasSel := a.SelectedObj >= 0 && a.SelectedObj < len(a.Spec.Brushes)
	if hasSel {
		a.pushUndo()
		bObj := &a.Spec.Brushes[a.SelectedObj]
		if mult > 0 {
			bObj.Scale.X = clampAxisScale(bObj.Scale.X * mult)
			bObj.Scale.Y = clampAxisScale(bObj.Scale.Y * mult)
			bObj.Scale.Z = clampAxisScale(bObj.Scale.Z * mult)
		} else {
			bObj.Scale.X = clampAxisScale(bObj.Scale.X + dx)
			bObj.Scale.Y = clampAxisScale(bObj.Scale.Y + dy)
			bObj.Scale.Z = clampAxisScale(bObj.Scale.Z + dz)
		}
		a.StatusMsg = fmt.Sprintf("%s -> %s (%.2f, %.2f, %.2f)", label, bObj.Name, bObj.Scale.X, bObj.Scale.Y, bObj.Scale.Z)
		return
	}
	if mult > 0 {
		a.CurScale.X = clampAxisScale(a.CurScale.X * mult)
		a.CurScale.Y = clampAxisScale(a.CurScale.Y * mult)
		a.CurScale.Z = clampAxisScale(a.CurScale.Z * mult)
	} else {
		a.CurScale.X = clampAxisScale(a.CurScale.X + dx)
		a.CurScale.Y = clampAxisScale(a.CurScale.Y + dy)
		a.CurScale.Z = clampAxisScale(a.CurScale.Z + dz)
	}
	a.StatusMsg = fmt.Sprintf("%s -> Brush (%.2f, %.2f, %.2f)", label, a.CurScale.X, a.CurScale.Y, a.CurScale.Z)
}

func (a *wbBuilderApp) handleScaleShortcuts() {
	shift := rl.IsKeyDown(rl.KeyLeftShift) || rl.IsKeyDown(rl.KeyRightShift)
	step := float32(0.5)
	if shift {
		step = 1.0
	}

	// Uniform + / - (or 1.25x / 0.8x with Shift)
	if rl.IsKeyPressed(rl.KeyEqual) || rl.IsKeyPressed(rl.KeyKpAdd) {
		if shift {
			a.adjustSelectedOrCursorScale(0, 0, 0, 1.25, "Scale 1.25x")
		} else {
			a.adjustSelectedOrCursorScale(step, step, step, 0, "Scale +")
		}
	}
	if rl.IsKeyPressed(rl.KeyMinus) || rl.IsKeyPressed(rl.KeyKpSubtract) {
		if shift {
			a.adjustSelectedOrCursorScale(0, 0, 0, 0.8, "Scale 0.8x")
		} else {
			a.adjustSelectedOrCursorScale(-step, -step, -step, 0, "Scale -")
		}
	}

	// X axis (or cycle selected Anchor & focus camera when an Anchor is selected): [ / ]
	if rl.IsKeyPressed(rl.KeyLeftBracket) {
		if a.SelectedObj < 0 && a.SelectedAnc >= 0 && len(a.Spec.Anchors) > 0 {
			a.SelectedAnc = (a.SelectedAnc + len(a.Spec.Anchors) - 1) % len(a.Spec.Anchors)
			anc := a.Spec.Anchors[a.SelectedAnc]
			a.jumpCameraToAnchor(anc)
			a.StatusMsg = fmt.Sprintf("Anchor [%d/%d]: %s:%s", a.SelectedAnc+1, len(a.Spec.Anchors), anc.Kind, anc.Label)
		} else {
			a.adjustSelectedOrCursorScale(-step, 0, 0, 0, "Scale X -")
		}
	}
	if rl.IsKeyPressed(rl.KeyRightBracket) {
		if a.SelectedObj < 0 && a.SelectedAnc >= 0 && len(a.Spec.Anchors) > 0 {
			a.SelectedAnc = (a.SelectedAnc + 1) % len(a.Spec.Anchors)
			anc := a.Spec.Anchors[a.SelectedAnc]
			a.jumpCameraToAnchor(anc)
			a.StatusMsg = fmt.Sprintf("Anchor [%d/%d]: %s:%s", a.SelectedAnc+1, len(a.Spec.Anchors), anc.Kind, anc.Label)
		} else {
			a.adjustSelectedOrCursorScale(step, 0, 0, 0, "Scale X +")
		}
	}

	// Y axis (height): ; / '
	if rl.IsKeyPressed(rl.KeySemicolon) {
		a.adjustSelectedOrCursorScale(0, -step, 0, 0, "Scale Y -")
	}
	if rl.IsKeyPressed(rl.KeyApostrophe) {
		a.adjustSelectedOrCursorScale(0, step, 0, 0, "Scale Y +")
	}

	// Z axis (or Portal radius when a Portal anchor is selected): , / .
	if rl.IsKeyPressed(rl.KeyComma) {
		if a.SelectedObj < 0 && a.SelectedAnc >= 0 && a.SelectedAnc < len(a.Spec.Anchors) && a.Spec.Anchors[a.SelectedAnc].Kind == wbAnchorPortal {
			a.pushUndo()
			r := a.Spec.Anchors[a.SelectedAnc].Radius - 0.25
			if r < 0.5 {
				r = 0.5
			}
			a.Spec.Anchors[a.SelectedAnc].Radius = r
			a.StatusMsg = fmt.Sprintf("Portal radius -> %.2f", r)
		} else {
			a.adjustSelectedOrCursorScale(0, 0, -step, 0, "Scale Z -")
		}
	}
	if rl.IsKeyPressed(rl.KeyPeriod) {
		if a.SelectedObj < 0 && a.SelectedAnc >= 0 && a.SelectedAnc < len(a.Spec.Anchors) && a.Spec.Anchors[a.SelectedAnc].Kind == wbAnchorPortal {
			a.pushUndo()
			r := a.Spec.Anchors[a.SelectedAnc].Radius + 0.25
			if r > 12.0 {
				r = 12.0
			}
			a.Spec.Anchors[a.SelectedAnc].Radius = r
			a.StatusMsg = fmt.Sprintf("Portal radius -> %.2f", r)
		} else {
			a.adjustSelectedOrCursorScale(0, 0, step, 0, "Scale Z +")
		}
	}

	// Reset scale: \
	if rl.IsKeyPressed(rl.KeyBackSlash) {
		if a.SelectedObj >= 0 && a.SelectedObj < len(a.Spec.Brushes) {
			a.pushUndo()
			bObj := &a.Spec.Brushes[a.SelectedObj]
			bObj.Scale = wbVec3{1, 1, 1}
			a.StatusMsg = "Reset scale -> " + bObj.Name + " (1.00, 1.00, 1.00)"
		} else {
			a.CurScale = wbVec3{2, 2, 2}
			a.StatusMsg = "Reset brush scale -> (2.00, 2.00, 2.00)"
		}
	}
}

func (a *wbBuilderApp) nudgeSelected() {
	if a.SelectedObj < 0 && a.SelectedAnc < 0 {
		return
	}
	ctrl := rl.IsKeyDown(rl.KeyLeftControl) || rl.IsKeyDown(rl.KeyRightControl)
	step := a.SnapStep
	if step <= 0 {
		step = 0.5
	}
	var dx, dy, dz float32
	if rl.IsKeyPressed(rl.KeyJ) {
		dx = -step
	}
	if rl.IsKeyPressed(rl.KeyL) && !ctrl {
		dx = step
	}
	if rl.IsKeyPressed(rl.KeyI) {
		dz = -step
	}
	if rl.IsKeyPressed(rl.KeyK) {
		dz = step
	}
	if rl.IsKeyPressed(rl.KeyU) {
		dy = -step
	}
	if rl.IsKeyPressed(rl.KeyO) {
		dy = step
	}
	if dx == 0 && dy == 0 && dz == 0 {
		return
	}
	a.pushUndo()
	if a.SelectedObj >= 0 && a.SelectedObj < len(a.Spec.Brushes) {
		a.Spec.Brushes[a.SelectedObj].Pos.X += dx
		a.Spec.Brushes[a.SelectedObj].Pos.Y += dy
		a.Spec.Brushes[a.SelectedObj].Pos.Z += dz
	} else if a.SelectedAnc >= 0 && a.SelectedAnc < len(a.Spec.Anchors) {
		a.Spec.Anchors[a.SelectedAnc].Pos.X += dx
		a.Spec.Anchors[a.SelectedAnc].Pos.Y += dy
		a.Spec.Anchors[a.SelectedAnc].Pos.Z += dz
	}
}

func (a *wbBuilderApp) popPresetDeck() {
	a.pushUndo()
	id := a.Spec.NextID
	a.Spec.NextID += 2
	p := a.CursorPos
	col := wbPalette[a.PaletteIdx]
	a.Spec.Brushes = append(a.Spec.Brushes,
		wbPlacedBrush{ID: id, Name: fmt.Sprintf("preset_deck_%d", id), Kind: wbBrushDeck, Pos: p, Scale: wbVec3{8, 0.5, 8}, Color: col},
		wbPlacedBrush{ID: id + 1, Name: fmt.Sprintf("preset_trim_%d", id+1), Kind: wbBrushDeck, Pos: wbVec3{p.X, p.Y + 0.5, p.Z + 3.8}, Scale: wbVec3{8, 0.12, 0.35}, Color: wbPalette[2]},
	)
	a.SelectedObj = len(a.Spec.Brushes) - 2
	a.StatusMsg = "Popped deck + trim preset"
}

func (a *wbBuilderApp) popPresetPortalArch() {
	a.pushUndo()
	id := a.Spec.NextID
	a.Spec.NextID += 2
	p := a.CursorPos
	col := wbPalette[a.PaletteIdx]
	a.Spec.Brushes = append(a.Spec.Brushes, wbPlacedBrush{
		ID: id, Name: fmt.Sprintf("preset_arch_%d", id), Kind: wbBrushArch,
		Pos: p, RotEuler: wbVec3{0, a.CurRotYaw, 0}, Scale: wbVec3{4.2, 3.6, 1.0}, Color: col,
	})
	urlVal := strings.TrimSpace(a.PortalURL)
	if urlVal == "" {
		urlVal = "127.0.0.1:7777"
	}
	a.Spec.Anchors = append(a.Spec.Anchors, wbPlacedAnchor{
		ID: id + 1, Kind: wbAnchorPortal, Label: fmt.Sprintf("gate_%d", id+1),
		URL: urlVal, Radius: 1.75, Pos: p, YawRad: a.CurRotYaw,
	})
	a.SelectedAnc = len(a.Spec.Anchors) - 1
	a.StatusMsg = "Popped arch + portal anchor preset"
}

func (a *wbBuilderApp) popPresetRampCover() {
	a.pushUndo()
	id := a.Spec.NextID
	a.Spec.NextID += 2
	p := a.CursorPos
	col := wbPalette[a.PaletteIdx]
	a.Spec.Brushes = append(a.Spec.Brushes,
		wbPlacedBrush{ID: id, Name: fmt.Sprintf("preset_ramp_%d", id), Kind: wbBrushRamp, Pos: p, RotEuler: wbVec3{0, a.CurRotYaw, 0}, Scale: wbVec3{3, 1.5, 4.5}, Color: col},
		wbPlacedBrush{ID: id + 1, Name: fmt.Sprintf("preset_wall_%d", id+1), Kind: wbBrushWall, Pos: wbVec3{p.X, p.Y + 1.5, p.Z - 3.5}, RotEuler: wbVec3{0, a.CurRotYaw, 0}, Scale: wbVec3{5, 2.2, 0.4}, Color: wbPalette[5]},
	)
	a.SelectedObj = len(a.Spec.Brushes) - 2
	a.StatusMsg = "Popped ramp + wall cover preset"
}

func (a *wbBuilderApp) popPresetWaypointLoop() {
	a.pushUndo()
	baseID := a.Spec.NextID
	a.Spec.NextID += 3
	p := a.CursorPos
	for i := 0; i < 3; i++ {
		ang := float64(i) * (2.0 * math.Pi / 3.0)
		pt := wbVec3{
			X: p.X + float32(math.Cos(ang)*4.0),
			Y: p.Y,
			Z: p.Z + float32(math.Sin(ang)*4.0),
		}
		a.Spec.Anchors = append(a.Spec.Anchors, wbPlacedAnchor{
			ID: baseID + i, Kind: wbAnchorWaypoint, Label: fmt.Sprintf("patrol_%d", i+1),
			Pos: pt, YawRad: float32(ang),
		})
	}
	a.SelectedAnc = len(a.Spec.Anchors) - 1
	a.StatusMsg = "Popped 3-point NPC_WAYPOINT patrol loop"
}

func (a *wbBuilderApp) popStampPillarRow() {
	a.pushUndo()
	p := a.CursorPos
	col := wbPalette[a.PaletteIdx]
	dirX := float32(math.Sin(float64(a.CurRotYaw)))
	dirZ := float32(math.Cos(float64(a.CurRotYaw)))
	spacing := float32(4.0)
	for i := 0; i < 4; i++ {
		id := a.Spec.NextID
		a.Spec.NextID++
		off := float32(i) * spacing
		a.Spec.Brushes = append(a.Spec.Brushes, wbPlacedBrush{
			ID: id, Name: fmt.Sprintf("row_pillar_%d", id), Kind: wbBrushPillar,
			Pos: wbVec3{p.X + dirX*off, p.Y, p.Z + dirZ*off},
			RotEuler: wbVec3{0, a.CurRotYaw, 0}, Scale: wbVec3{1.1, 4.8, 1.1},
			Color: col, Emissive: a.PaletteIdx == 1 || a.PaletteIdx == 2 || a.PaletteIdx == 3,
		})
	}
	a.SelectedObj = len(a.Spec.Brushes) - 1
	a.SelectedAnc = -1
	a.StatusMsg = "Stamped row of 4 pillars along cursor facing"
}

func (a *wbBuilderApp) popStampFencePerimeter() {
	a.pushUndo()
	p := a.CursorPos
	col := wbPalette[a.PaletteIdx]
	half := float32(4.0)
	sides := []struct {
		dx, dz, yaw float32
	}{
		{0, half, 0},
		{0, -half, 0},
		{half, 0, math.Pi * 0.5},
		{-half, 0, math.Pi * 0.5},
	}
	for _, s := range sides {
		id := a.Spec.NextID
		a.Spec.NextID++
		a.Spec.Brushes = append(a.Spec.Brushes, wbPlacedBrush{
			ID: id, Name: fmt.Sprintf("enclosure_fence_%d", id), Kind: wbBrushFence,
			Pos: wbVec3{p.X + s.dx, p.Y, p.Z + s.dz},
			RotEuler: wbVec3{0, s.yaw, 0}, Scale: wbVec3{half * 2, 1.3, 0.25}, Color: col,
		})
	}
	a.SelectedObj = len(a.Spec.Brushes) - 1
	a.SelectedAnc = -1
	a.StatusMsg = "Stamped 4-sided perimeter fence enclosure"
}

func (a *wbBuilderApp) popStampWaypointRing() {
	a.pushUndo()
	p := a.CursorPos
	radius := float32(6.0)
	for i := 0; i < 4; i++ {
		id := a.Spec.NextID
		a.Spec.NextID++
		ang := float64(i) * (math.Pi * 0.5)
		wpPos := wbVec3{
			X: p.X + float32(math.Cos(ang))*radius,
			Y: p.Y,
			Z: p.Z + float32(math.Sin(ang))*radius,
		}
		a.Spec.Anchors = append(a.Spec.Anchors, wbPlacedAnchor{
			ID: id, Kind: wbAnchorWaypoint, Label: fmt.Sprintf("ring_wp_%d", i+1),
			Pos: wpPos, YawRad: float32(ang + math.Pi*0.5),
		})
	}
	a.SelectedAnc = len(a.Spec.Anchors) - 1
	a.SelectedObj = -1
	a.StatusMsg = "Stamped 4-point NPC_WAYPOINT ring around cursor"
}

func (a *wbBuilderApp) duplicateSelected() {
	if a.SelectedObj >= 0 && a.SelectedObj < len(a.Spec.Brushes) {
		a.pushUndo()
		cp := a.Spec.Brushes[a.SelectedObj]
		cp.ID = a.Spec.NextID
		a.Spec.NextID++
		cp.Name = fmt.Sprintf("%s_%d", cp.Kind, cp.ID)
		cp.Pos.X += a.SnapStep
		a.Spec.Brushes = append(a.Spec.Brushes, cp)
		a.SelectedObj = len(a.Spec.Brushes) - 1
		a.StatusMsg = "Popped duplicate " + cp.Name
		return
	}
	if a.SelectedAnc >= 0 && a.SelectedAnc < len(a.Spec.Anchors) {
		a.pushUndo()
		cp := a.Spec.Anchors[a.SelectedAnc]
		cp.ID = a.Spec.NextID
		a.Spec.NextID++
		cp.Pos.X += a.SnapStep
		a.Spec.Anchors = append(a.Spec.Anchors, cp)
		a.SelectedAnc = len(a.Spec.Anchors) - 1
		a.StatusMsg = "Popped duplicate anchor"
	}
}

func (a *wbBuilderApp) placeBrush() {
	a.pushUndo()
	id := a.Spec.NextID
	a.Spec.NextID++
	bObj := wbPlacedBrush{
		ID: id, Name: fmt.Sprintf("%s_%d", a.BrushKind, id),
		Kind: a.BrushKind, NoCollide: a.NoCollide,
		Pos: a.CursorPos, RotEuler: wbVec3{0, a.CurRotYaw, 0},
		Scale: a.CurScale, Color: wbPalette[a.PaletteIdx],
	}
	switch a.BrushKind {
	case wbBrushDeck:
		bObj.Scale = wbVec3{a.CurScale.X * 2, 0.4, a.CurScale.Z * 2}
	case wbBrushPillar:
		bObj.Scale = wbVec3{1.1, a.CurScale.Y * 2.4, 1.1}
	case wbBrushRamp:
		bObj.Scale = wbVec3{a.CurScale.X, float32(math.Max(0.5, float64(a.CurScale.Y))), a.CurScale.Z * 1.5}
	case wbBrushWall:
		bObj.Scale = wbVec3{a.CurScale.X * 2, float32(math.Max(1.5, float64(a.CurScale.Y*1.4))), 0.4}
	case wbBrushPrism:
		bObj.Scale = wbVec3{a.CurScale.X, float32(math.Max(1.2, float64(a.CurScale.Y*1.6))), a.CurScale.Z}
	case wbBrushArch:
		bObj.Scale = wbVec3{float32(math.Max(2.0, float64(a.CurScale.X*1.8))), float32(math.Max(2.2, float64(a.CurScale.Y*1.6))), float32(math.Max(0.8, float64(a.CurScale.Z*0.6)))}
	case wbBrushStairs:
		bObj.Scale = wbVec3{a.CurScale.X, float32(math.Max(1.0, float64(a.CurScale.Y))), a.CurScale.Z * 1.5}
	case wbBrushCylinder:
		bObj.Scale = wbVec3{a.CurScale.X, float32(math.Max(1.0, float64(a.CurScale.Y*1.5))), a.CurScale.Z}
	case wbBrushCone, wbBrushPyramid, wbBrushDome:
		bObj.Scale = wbVec3{a.CurScale.X, float32(math.Max(1.2, float64(a.CurScale.Y*1.4))), a.CurScale.Z}
	case wbBrushBridge:
		bObj.Scale = wbVec3{float32(math.Max(3.0, float64(a.CurScale.X*2.0))), float32(math.Max(0.8, float64(a.CurScale.Y*0.6))), float32(math.Max(2.0, float64(a.CurScale.Z*1.5)))}
	case wbBrushFence:
		bObj.Scale = wbVec3{float32(math.Max(2.0, float64(a.CurScale.X*1.5))), float32(math.Max(0.8, float64(a.CurScale.Y*0.6))), 0.25}
	case wbBrushPlatform:
		bObj.Scale = wbVec3{float32(math.Max(3.0, float64(a.CurScale.X*1.8))), float32(math.Max(1.2, float64(a.CurScale.Y*0.9))), float32(math.Max(3.0, float64(a.CurScale.Z*1.8)))}
	case wbBrushTunnel:
		bObj.Scale = wbVec3{float32(math.Max(3.0, float64(a.CurScale.X*1.8))), float32(math.Max(2.4, float64(a.CurScale.Y*1.5))), float32(math.Max(3.0, float64(a.CurScale.Z*2.0)))}
	case wbBrushPropGLB:
		if len(a.Props) > 0 {
			bObj.PropFile = a.Props[a.PropIdx].Path
			bObj.Name = fmt.Sprintf("prop_%s_%d", a.Props[a.PropIdx].Name, id)
		}
	}
	a.Spec.Brushes = append(a.Spec.Brushes, bObj)
	a.SelectedObj = len(a.Spec.Brushes) - 1
	a.SelectedAnc = -1
	a.StatusMsg = fmt.Sprintf("Popped %s at (%.1f, %.1f, %.1f)", bObj.Name, bObj.Pos.X, bObj.Pos.Y, bObj.Pos.Z)
}

func (a *wbBuilderApp) placeAnchor() {
	if a.AnchorKind == wbAnchorSpawn {
		a.setDefaultSpawn(a.CursorPos)
		a.StatusMsg = fmt.Sprintf("Set DEFAULT SPAWN -> (%.1f, %.1f, %.1f)", a.CursorPos.X, a.CursorPos.Y, a.CursorPos.Z)
		return
	}
	a.pushUndo()
	id := a.Spec.NextID
	a.Spec.NextID++
	lbl := a.AnchorLabel
	if a.AnchorKind == wbAnchorWaypoint {
		lbl = fmt.Sprintf("wp_%d", id)
	} else if a.AnchorKind == wbAnchorPortal {
		lbl = fmt.Sprintf("portal_%d", id)
	}
	anc := wbPlacedAnchor{
		ID: id, Kind: a.AnchorKind, Label: lbl,
		URL: a.PortalURL, Radius: 1.75,
		Pos: a.CursorPos, YawRad: a.CurRotYaw,
	}
	a.Spec.Anchors = append(a.Spec.Anchors, anc)
	a.SelectedAnc = len(a.Spec.Anchors) - 1
	a.SelectedObj = -1
	a.StatusMsg = fmt.Sprintf("Placed %s:%s at (%.1f, %.1f, %.1f)", anc.Kind, anc.Label, anc.Pos.X, anc.Pos.Y, anc.Pos.Z)
}

func (a *wbBuilderApp) selectNearest() {
	mp := rl.GetMousePosition()
	if a.MouseLook {
		mp = rl.NewVector2(float32(rl.GetScreenWidth())*0.5, float32(rl.GetScreenHeight())*0.5)
	}
	ray := rl.GetScreenToWorldRay(mp, a.Cam)

	bestHitDist := float32(1e9)
	hitObj := -1
	hitAnc := -1

	for i, anc := range a.Spec.Anchors {
		rad := float32(0.75)
		if anc.Kind == wbAnchorPortal && anc.Radius > 0 {
			rad = float32(math.Max(0.85, float64(anc.Radius)*0.65))
		}
		col := rl.GetRayCollisionSphere(ray, rl.NewVector3(anc.Pos.X, anc.Pos.Y+0.6, anc.Pos.Z), rad)
		if col.Hit && col.Distance < bestHitDist {
			bestHitDist = col.Distance
			hitAnc = i
			hitObj = -1
		}
	}

	for i, bObj := range a.Spec.Brushes {
		c := float32(math.Abs(math.Cos(float64(bObj.RotEuler.Y))))
		s := float32(math.Abs(math.Sin(float64(bObj.RotEuler.Y))))
		hx := (bObj.Scale.X*c + bObj.Scale.Z*s) * 0.5
		hz := (bObj.Scale.X*s + bObj.Scale.Z*c) * 0.5
		hy := bObj.Scale.Y
		if hy < 0.25 {
			hy = 0.25
		}
		bbox := rl.NewBoundingBox(
			rl.NewVector3(bObj.Pos.X-hx, bObj.Pos.Y, bObj.Pos.Z-hz),
			rl.NewVector3(bObj.Pos.X+hx, bObj.Pos.Y+hy, bObj.Pos.Z+hz),
		)
		col := rl.GetRayCollisionBox(ray, bbox)
		if col.Hit && col.Distance < bestHitDist {
			bestHitDist = col.Distance
			hitObj = i
			hitAnc = -1
		}
	}

	if hitAnc >= 0 {
		a.SelectedAnc = hitAnc
		a.SelectedObj = -1
		anc := a.Spec.Anchors[hitAnc]
		a.StatusMsg = fmt.Sprintf("Ray-selected %s:%s ([ / ]: Cycle Anchors, Z: Move to Cursor)", anc.Kind, anc.Label)
		return
	}
	if hitObj >= 0 {
		a.SelectedObj = hitObj
		a.SelectedAnc = -1
		a.StatusMsg = fmt.Sprintf("Ray-selected %s (Z: Move to Cursor, F4: Glow, Y: Lua)", a.Spec.Brushes[hitObj].Name)
		return
	}

	// Fallback: nearest to 3D cursor if click missed geometry
	bestObj := -1
	bestObjD := float32(1e9)
	for i, bObj := range a.Spec.Brushes {
		dx, dy, dz := bObj.Pos.X-a.CursorPos.X, bObj.Pos.Y-a.CursorPos.Y, bObj.Pos.Z-a.CursorPos.Z
		d := float32(math.Sqrt(float64(dx*dx + dy*dy + dz*dz)))
		if d < bestObjD {
			bestObjD = d
			bestObj = i
		}
	}
	a.SelectedObj = bestObj
	a.SelectedAnc = -1
	if bestObj >= 0 {
		a.StatusMsg = fmt.Sprintf("Selected %s (Z: Move to Cursor, IJKL/UO: Nudge)", a.Spec.Brushes[bestObj].Name)
	}
}

func (a *wbBuilderApp) deleteSelected() {
	if a.SelectedObj >= 0 && a.SelectedObj < len(a.Spec.Brushes) {
		a.pushUndo()
		nm := a.Spec.Brushes[a.SelectedObj].Name
		a.Spec.Brushes = append(a.Spec.Brushes[:a.SelectedObj], a.Spec.Brushes[a.SelectedObj+1:]...)
		a.SelectedObj = -1
		a.StatusMsg = "Removed " + nm
		return
	}
	if a.SelectedAnc >= 0 && a.SelectedAnc < len(a.Spec.Anchors) {
		a.pushUndo()
		a.Spec.Anchors = append(a.Spec.Anchors[:a.SelectedAnc], a.Spec.Anchors[a.SelectedAnc+1:]...)
		a.SelectedAnc = -1
		a.StatusMsg = "Removed anchor"
	}
}

func (a *wbBuilderApp) drawGrid() {
	rl.DrawGrid(int32(a.Spec.GridSize), a.SnapStep)
	rl.DrawLine3D(rl.NewVector3(-20, 0.02, 0), rl.NewVector3(20, 0.02, 0), rl.Red)
	rl.DrawLine3D(rl.NewVector3(0, 0.02, -20), rl.NewVector3(0, 0.02, 20), rl.Blue)
}

func (a *wbBuilderApp) drawBrushes() {
	for i, bObj := range a.Spec.Brushes {
		col := toRLCol(bObj.Color)
		if a.NightView && !bObj.Emissive {
			col.R = uint8(float32(col.R) * 0.75)
			col.G = uint8(float32(col.G) * 0.80)
			col.B = uint8(math.Min(255, float64(col.B)*1.12))
		}
		wire := rl.Black
		if bObj.NoCollide {
			wire = rl.Yellow
		}
		if i == a.SelectedObj {
			wire = rl.White
		}
		if bObj.Kind == wbBrushPropGLB && bObj.PropFile != "" {
			if pa := a.findProp(bObj.PropFile); pa != nil {
				rl.DrawModelEx(pa.Model, rl.NewVector3(bObj.Pos.X, bObj.Pos.Y, bObj.Pos.Z),
					rl.NewVector3(0, 1, 0), bObj.RotEuler.Y*180/math.Pi,
					rl.NewVector3(bObj.Scale.X, bObj.Scale.Y, bObj.Scale.Z), col)
				if i == a.SelectedObj || bObj.NoCollide {
					rl.PushMatrix()
					rl.Translatef(bObj.Pos.X, bObj.Pos.Y, bObj.Pos.Z)
					rl.Rotatef(bObj.RotEuler.Y*180/math.Pi, 0, 1, 0)
					rl.DrawCubeWires(rl.NewVector3(0, bObj.Scale.Y*0.5, 0), bObj.Scale.X, bObj.Scale.Y, bObj.Scale.Z, wire)
					rl.PopMatrix()
				}
				continue
			}
		}

		rl.PushMatrix()
		rl.Translatef(bObj.Pos.X, bObj.Pos.Y, bObj.Pos.Z)
		rl.Rotatef(bObj.RotEuler.Y*180/math.Pi, 0, 1, 0)
		localCenter := rl.NewVector3(0, bObj.Scale.Y*0.5, 0)

		switch bObj.Kind {
		case wbBrushRamp:
			if a.HasRampMod {
				rl.DrawModelEx(a.RampModel, rl.NewVector3(0, 0, 0),
					rl.NewVector3(0, 1, 0), 0,
					rl.NewVector3(bObj.Scale.X, bObj.Scale.Y, bObj.Scale.Z), col)
			} else {
				rl.DrawCube(localCenter, bObj.Scale.X, bObj.Scale.Y*0.5, bObj.Scale.Z, col)
			}
			if i == a.SelectedObj || bObj.NoCollide {
				rl.DrawCubeWires(localCenter, bObj.Scale.X, bObj.Scale.Y, bObj.Scale.Z, wire)
			}
		case wbBrushPrism:
			rl.DrawCylinder(rl.NewVector3(0, 0, 0), bObj.Scale.X*0.5, bObj.Scale.Z*0.5, bObj.Scale.Y, 6, col)
			if i == a.SelectedObj || bObj.NoCollide {
				rl.DrawCylinderWires(rl.NewVector3(0, 0, 0), bObj.Scale.X*0.5, bObj.Scale.Z*0.5, bObj.Scale.Y, 6, wire)
			}
		case wbBrushArch:
			postW := bObj.Scale.X * 0.22
			postH := bObj.Scale.Y * 0.80
			rl.DrawCube(rl.NewVector3(-bObj.Scale.X*0.39, postH*0.5, 0), postW, postH, bObj.Scale.Z, col)
			rl.DrawCube(rl.NewVector3(bObj.Scale.X*0.39, postH*0.5, 0), postW, postH, bObj.Scale.Z, col)
			rl.DrawCube(rl.NewVector3(0, bObj.Scale.Y*0.90, 0), bObj.Scale.X, bObj.Scale.Y*0.20, bObj.Scale.Z, col)
			if i == a.SelectedObj || bObj.NoCollide {
				rl.DrawCubeWires(localCenter, bObj.Scale.X, bObj.Scale.Y, bObj.Scale.Z, wire)
			}
		case wbBrushStairs:
			steps := 4
			for sIdx := 0; sIdx < steps; sIdx++ {
				frac := float32(sIdx+1) / float32(steps)
				shH := bObj.Scale.Y * frac
				szZ := bObj.Scale.Z / float32(steps)
				zOff := bObj.Scale.Z*0.5 - (float32(sIdx)+0.5)*szZ
				rl.DrawCube(rl.NewVector3(0, shH*0.5, zOff), bObj.Scale.X, shH, szZ, col)
			}
			if i == a.SelectedObj || bObj.NoCollide {
				rl.DrawCubeWires(localCenter, bObj.Scale.X, bObj.Scale.Y, bObj.Scale.Z, wire)
			}
		case wbBrushCylinder:
			rl.DrawCylinder(rl.NewVector3(0, 0, 0), bObj.Scale.X*0.5, bObj.Scale.Z*0.5, bObj.Scale.Y, 16, col)
			if i == a.SelectedObj || bObj.NoCollide {
				rl.DrawCylinderWires(rl.NewVector3(0, 0, 0), bObj.Scale.X*0.5, bObj.Scale.Z*0.5, bObj.Scale.Y, 16, wire)
			}
		case wbBrushCone:
			rl.DrawCylinder(rl.NewVector3(0, 0, 0), bObj.Scale.X*0.5, 0.04, bObj.Scale.Y, 14, col)
			if i == a.SelectedObj || bObj.NoCollide {
				rl.DrawCylinderWires(rl.NewVector3(0, 0, 0), bObj.Scale.X*0.5, 0.04, bObj.Scale.Y, 14, wire)
			}
		case wbBrushPyramid:
			rl.DrawCylinder(rl.NewVector3(0, 0, 0), bObj.Scale.X*0.55, 0.04, bObj.Scale.Y, 4, col)
			if i == a.SelectedObj || bObj.NoCollide {
				rl.DrawCubeWires(localCenter, bObj.Scale.X, bObj.Scale.Y, bObj.Scale.Z, wire)
			}
		case wbBrushBridge:
			deckH := bObj.Scale.Y * 0.35
			rl.DrawCube(rl.NewVector3(0, deckH*0.5, 0), bObj.Scale.X, deckH, bObj.Scale.Z, col)
			rl.DrawCube(rl.NewVector3(0, deckH+bObj.Scale.Y*0.25, bObj.Scale.Z*0.42), bObj.Scale.X, bObj.Scale.Y*0.5, 0.2, col)
			rl.DrawCube(rl.NewVector3(0, deckH+bObj.Scale.Y*0.25, -bObj.Scale.Z*0.42), bObj.Scale.X, bObj.Scale.Y*0.5, 0.2, col)
			if i == a.SelectedObj || bObj.NoCollide {
				rl.DrawCubeWires(localCenter, bObj.Scale.X, bObj.Scale.Y, bObj.Scale.Z, wire)
			}
		case wbBrushFence:
			rl.DrawCube(rl.NewVector3(0, bObj.Scale.Y*0.75, 0), bObj.Scale.X, bObj.Scale.Y*0.22, bObj.Scale.Z, col)
			rl.DrawCube(rl.NewVector3(0, bObj.Scale.Y*0.35, 0), bObj.Scale.X, bObj.Scale.Y*0.18, bObj.Scale.Z, col)
			rl.DrawCube(rl.NewVector3(-bObj.Scale.X*0.45, bObj.Scale.Y*0.5, 0), 0.22, bObj.Scale.Y, bObj.Scale.Z*1.3, col)
			rl.DrawCube(rl.NewVector3(bObj.Scale.X*0.45, bObj.Scale.Y*0.5, 0), 0.22, bObj.Scale.Y, bObj.Scale.Z*1.3, col)
			if i == a.SelectedObj || bObj.NoCollide {
				rl.DrawCubeWires(localCenter, bObj.Scale.X, bObj.Scale.Y, bObj.Scale.Z, wire)
			}
		case wbBrushPlatform:
			topH := bObj.Scale.Y * 0.25
			legH := bObj.Scale.Y - topH
			rl.DrawCube(rl.NewVector3(0, legH+topH*0.5, 0), bObj.Scale.X, topH, bObj.Scale.Z, col)
			for _, sx := range []float32{-0.38, 0.38} {
				for _, sz := range []float32{-0.38, 0.38} {
					rl.DrawCube(rl.NewVector3(bObj.Scale.X*sx, legH*0.5, bObj.Scale.Z*sz), 0.35, legH, 0.35, col)
				}
			}
			if i == a.SelectedObj || bObj.NoCollide {
				rl.DrawCubeWires(localCenter, bObj.Scale.X, bObj.Scale.Y, bObj.Scale.Z, wire)
			}
		case wbBrushTunnel:
			postW := bObj.Scale.X * 0.18
			postH := bObj.Scale.Y * 0.78
			rl.DrawCube(rl.NewVector3(-bObj.Scale.X*0.41, postH*0.5, 0), postW, postH, bObj.Scale.Z, col)
			rl.DrawCube(rl.NewVector3(bObj.Scale.X*0.41, postH*0.5, 0), postW, postH, bObj.Scale.Z, col)
			rl.DrawCube(rl.NewVector3(0, bObj.Scale.Y*0.88, 0), bObj.Scale.X, bObj.Scale.Y*0.22, bObj.Scale.Z, col)
			if i == a.SelectedObj || bObj.NoCollide {
				rl.DrawCubeWires(localCenter, bObj.Scale.X, bObj.Scale.Y, bObj.Scale.Z, wire)
			}
		case wbBrushDome:
			rl.DrawSphere(rl.NewVector3(0, bObj.Scale.Y*0.35, 0), bObj.Scale.X*0.5, col)
			if i == a.SelectedObj || bObj.NoCollide {
				rl.DrawSphereWires(rl.NewVector3(0, bObj.Scale.Y*0.35, 0), bObj.Scale.X*0.5, 10, 10, wire)
			}
		default:
			rl.DrawCube(localCenter, bObj.Scale.X, bObj.Scale.Y, bObj.Scale.Z, col)
			rl.DrawCubeWires(localCenter, bObj.Scale.X, bObj.Scale.Y, bObj.Scale.Z, wire)
		}
		rl.PopMatrix()
	}
}

func (a *wbBuilderApp) drawWaypointLines() {
	var wps []wbPlacedAnchor
	for _, anc := range a.Spec.Anchors {
		if anc.Kind == wbAnchorWaypoint {
			wps = append(wps, anc)
		}
	}
	for i := 0; i+1 < len(wps); i++ {
		p1 := rl.NewVector3(wps[i].Pos.X, wps[i].Pos.Y+0.4, wps[i].Pos.Z)
		p2 := rl.NewVector3(wps[i+1].Pos.X, wps[i+1].Pos.Y+0.4, wps[i+1].Pos.Z)
		rl.DrawLine3D(p1, p2, rl.Gold)
	}
}

func (a *wbBuilderApp) drawAnchors() {
	for i, anc := range a.Spec.Anchors {
		p := rl.NewVector3(anc.Pos.X, anc.Pos.Y+0.45, anc.Pos.Z)
		c := rl.Lime
		if anc.Kind == wbAnchorPortal {
			c = rl.SkyBlue
		} else if anc.Kind == wbAnchorWaypoint {
			c = rl.Gold
		}
		rl.DrawSphere(p, 0.35, c)
		dir := rl.NewVector3(
			anc.Pos.X+float32(math.Sin(float64(anc.YawRad)))*1.35,
			anc.Pos.Y+0.45,
			anc.Pos.Z+float32(math.Cos(float64(anc.YawRad)))*1.35,
		)
		rl.DrawLine3D(p, dir, rl.RayWhite)

		// Visual ring for Spawn pads and Portal trigger radii
		if anc.Kind == wbAnchorPortal {
			rad := anc.Radius
			if rad <= 0 {
				rad = 1.75
			}
			rl.DrawCircle3D(rl.NewVector3(anc.Pos.X, anc.Pos.Y+0.05, anc.Pos.Z), rad, rl.NewVector3(1, 0, 0), 90, rl.SkyBlue)
			rl.DrawCylinderWires(rl.NewVector3(anc.Pos.X, anc.Pos.Y, anc.Pos.Z), rad, rad, 2.2, 16, rl.NewColor(56, 189, 248, 160))
		} else if anc.Kind == wbAnchorSpawn {
			rl.DrawCircle3D(rl.NewVector3(anc.Pos.X, anc.Pos.Y+0.05, anc.Pos.Z), 1.1, rl.NewVector3(1, 0, 0), 90, rl.Lime)
			rl.DrawCylinderWires(rl.NewVector3(anc.Pos.X, anc.Pos.Y, anc.Pos.Z), 0.75, 0.75, 1.8, 12, rl.NewColor(74, 222, 128, 150))
		}

		if i == a.SelectedAnc {
			rl.DrawSphereWires(p, 0.58, 10, 10, rl.White)
		}
	}
}

func (a *wbBuilderApp) drawGhost() {
	sc := a.CurScale
	switch a.BrushKind {
	case wbBrushDeck:
		sc = wbVec3{a.CurScale.X * 2, 0.4, a.CurScale.Z * 2}
	case wbBrushPillar:
		sc = wbVec3{1.1, a.CurScale.Y * 2.4, 1.1}
	case wbBrushRamp:
		sc = wbVec3{a.CurScale.X, float32(math.Max(0.5, float64(a.CurScale.Y))), a.CurScale.Z * 1.5}
	case wbBrushWall:
		sc = wbVec3{a.CurScale.X * 2, float32(math.Max(1.5, float64(a.CurScale.Y*1.4))), 0.4}
	case wbBrushPrism:
		sc = wbVec3{a.CurScale.X, float32(math.Max(1.2, float64(a.CurScale.Y*1.6))), a.CurScale.Z}
	case wbBrushArch:
		sc = wbVec3{float32(math.Max(2.0, float64(a.CurScale.X*1.8))), float32(math.Max(2.2, float64(a.CurScale.Y*1.6))), float32(math.Max(0.8, float64(a.CurScale.Z*0.6)))}
	case wbBrushStairs:
		sc = wbVec3{a.CurScale.X, float32(math.Max(1.0, float64(a.CurScale.Y))), a.CurScale.Z * 1.5}
	case wbBrushCylinder:
		sc = wbVec3{a.CurScale.X, float32(math.Max(1.0, float64(a.CurScale.Y*1.5))), a.CurScale.Z}
	case wbBrushCone, wbBrushPyramid, wbBrushDome:
		sc = wbVec3{a.CurScale.X, float32(math.Max(1.2, float64(a.CurScale.Y*1.4))), a.CurScale.Z}
	case wbBrushBridge:
		sc = wbVec3{float32(math.Max(3.0, float64(a.CurScale.X*2.0))), float32(math.Max(0.8, float64(a.CurScale.Y*0.6))), float32(math.Max(2.0, float64(a.CurScale.Z*1.5)))}
	case wbBrushFence:
		sc = wbVec3{float32(math.Max(2.0, float64(a.CurScale.X*1.5))), float32(math.Max(0.8, float64(a.CurScale.Y*0.6))), 0.25}
	case wbBrushPlatform:
		sc = wbVec3{float32(math.Max(3.0, float64(a.CurScale.X*1.8))), float32(math.Max(1.2, float64(a.CurScale.Y*0.9))), float32(math.Max(3.0, float64(a.CurScale.Z*1.8)))}
	case wbBrushTunnel:
		sc = wbVec3{float32(math.Max(3.0, float64(a.CurScale.X*1.8))), float32(math.Max(2.4, float64(a.CurScale.Y*1.5))), float32(math.Max(3.0, float64(a.CurScale.Z*2.0)))}
	}

	rl.DrawCircle3D(rl.NewVector3(a.CursorPos.X, a.CursorPos.Y+0.02, a.CursorPos.Z), 0.35, rl.NewVector3(1, 0, 0), 90, rl.SkyBlue)
	rl.PushMatrix()
	rl.Translatef(a.CursorPos.X, a.CursorPos.Y, a.CursorPos.Z)
	rl.Rotatef(a.CurRotYaw*180/math.Pi, 0, 1, 0)
	if a.Mode == "anchor" {
		col := rl.Lime
		if a.AnchorKind == wbAnchorPortal {
			col = rl.SkyBlue
		} else if a.AnchorKind == wbAnchorWaypoint {
			col = rl.Gold
		}
		rl.DrawSphereWires(rl.NewVector3(0, 0.45, 0), 0.42, 8, 8, col)
		rl.DrawLine3D(rl.NewVector3(0, 0.45, 0), rl.NewVector3(0, 0.45, 1.35), rl.White)
	} else if a.Mode == "brush" {
		rl.DrawCubeWires(rl.NewVector3(0, sc.Y*0.5, 0), sc.X, sc.Y, sc.Z, rl.SkyBlue)
	}
	rl.PopMatrix()
}

func (a *wbBuilderApp) drawHUD() {
	// Anchor labels render first so HUD cards sit cleanly on top
	a.drawAnchorLabels2D()

	rl.DrawRectangle(12, 12, 528, 156, rl.NewColor(10, 14, 22, 232))
	rl.DrawRectangleLines(12, 12, 528, 156, rl.NewColor(56, 189, 248, 210))

	wbDrawText(fmt.Sprintf("REKTOR87 BUILDER // %s", a.Spec.WorldID), 22, 18, 17, rl.SkyBlue)
	wbDrawText("[F1] Help", 458, 20, 14, rl.Gold)

	// Clickable Mode Pills + Instant Spawn / Portal buttons
	drawPill := func(x, y, w, h int32, label string, active bool, accent rl.Color) {
		bg := rl.NewColor(20, 28, 42, 240)
		fg := rl.LightGray
		if active {
			bg = accent
			fg = rl.Black
		}
		rl.DrawRectangle(x, y, w, h, bg)
		rl.DrawRectangleLines(x, y, w, h, accent)
		wbDrawText(label, x+8, y+4, 13, fg)
	}
	drawPill(20, 44, 88, 22, "BRUSH", a.Mode == "brush", rl.SkyBlue)
	drawPill(114, 44, 94, 22, "ANCHOR", a.Mode == "anchor", rl.Lime)
	drawPill(214, 44, 90, 22, "SELECT", a.Mode == "select", rl.Gold)
	drawPill(320, 44, 106, 22, "F5:SPAWN", false, rl.Lime)
	drawPill(432, 44, 100, 22, "F6:PORTAL", false, rl.SkyBlue)

	if a.Mode == "anchor" {
		wbDrawText(fmt.Sprintf("Active Anchor: %s (1:Spawn  2:Portal  3:Waypoint) | Snap: %v (%.2f)", a.AnchorKind, a.GridSnap, a.SnapStep), 22, 74, 14, rl.RayWhite)
	} else {
		wbDrawText(fmt.Sprintf("Active Brush: %s [V:Cycle | 1-9/0] | Snap: %v (%.2f) | NoCol: %v", a.BrushKind, a.GridSnap, a.SnapStep, a.NoCollide), 22, 74, 14, rl.RayWhite)
	}
	sp := a.getDefaultSpawn()
	wbDrawText(fmt.Sprintf("Cursor: (%.1f, %.1f, %.1f) | Spawn: (%.1f, %.1f, %.1f) | Brushes: %d", a.CursorPos.X, a.CursorPos.Y, a.CursorPos.Z, sp.X, sp.Y, sp.Z, len(a.Spec.Brushes)), 22, 96, 14, rl.LightGray)
	wbDrawText("Click/Space: Place | MidClick: Select | Z: Move Sel to Cursor | R: Rotate", 22, 118, 13, rl.Gray)
	wbDrawText("T: AI Map | M: world.toml | Ctrl+Z: Undo | Enter: Export | F9: Test Run", 22, 138, 13, rl.Green)

	// Palette Swatches
	for i, c := range wbPalette {
		sx := int32(556 + i*30)
		rl.DrawRectangle(sx, 14, 24, 24, toRLCol(c))
		if i == a.PaletteIdx {
			rl.DrawRectangleLines(sx-2, 12, 28, 28, rl.White)
		}
	}

	a.drawSelectedInspector()
	if a.HelpOpen {
		a.drawHelpOverlay()
	}

	sw, sh := int32(rl.GetScreenWidth()), int32(rl.GetScreenHeight())
	rl.DrawRectangle(12, sh-36, sw-24, 26, rl.NewColor(10, 14, 22, 235))
	rl.DrawRectangleLines(12, sh-36, sw-24, 26, rl.NewColor(45, 65, 95, 200))
	wbDrawText(a.StatusMsg, 20, sh-30, 14, rl.RayWhite)
}

func (a *wbBuilderApp) drawAnchorLabels2D() {
	sw, sh := int32(rl.GetScreenWidth()), int32(rl.GetScreenHeight())
	for i, anc := range a.Spec.Anchors {
		wp := rl.NewVector3(anc.Pos.X, anc.Pos.Y+1.25, anc.Pos.Z)
		toCam := rl.Vector3Subtract(wp, a.Cam.Position)
		fwd := rl.Vector3Subtract(a.Cam.Target, a.Cam.Position)
		if rl.Vector3DotProduct(toCam, fwd) <= 0.1 {
			continue
		}
		sp := rl.GetWorldToScreen(wp, a.Cam)
		ix, iy := int32(sp.X), int32(sp.Y)
		if ix < 8 || ix > sw-160 || iy < 8 || iy > sh-48 {
			continue
		}
		lbl := string(anc.Kind)
		if anc.Label != "" {
			lbl += ":" + anc.Label
		}
		col := rl.Lime
		if anc.Kind == wbAnchorPortal {
			lbl += " -> " + anc.URL
			col = rl.SkyBlue
		} else if anc.Kind == wbAnchorWaypoint {
			col = rl.Gold
		}
		tw := wbMeasureText(lbl, 13)
		rl.DrawRectangle(ix-4, iy-2, tw+10, 18, rl.NewColor(10, 14, 22, 205))
		if i == a.SelectedAnc {
			rl.DrawRectangleLines(ix-4, iy-2, tw+10, 18, rl.White)
		}
		wbDrawText(lbl, ix, iy, 13, col)
	}
}

func (a *wbBuilderApp) drawSelectedInspector() {
	sw := int32(rl.GetScreenWidth())
	pw := int32(320)
	px := sw - pw - 12

	if a.SelectedAnc >= 0 && a.SelectedAnc < len(a.Spec.Anchors) {
		anc := a.Spec.Anchors[a.SelectedAnc]
		rl.DrawRectangle(px, 12, pw, 146, rl.NewColor(10, 14, 22, 232))
		rl.DrawRectangleLines(px, 12, pw, 146, rl.SkyBlue)
		wbDrawText(fmt.Sprintf("SELECTED %s", anc.Kind), px+10, 18, 15, rl.SkyBlue)
		wbDrawText(fmt.Sprintf("Label: %s", anc.Label), px+10, 38, 13, rl.RayWhite)
		wbDrawText(fmt.Sprintf("Pos  : (%.2f, %.2f, %.2f) Yaw:%.0f", anc.Pos.X, anc.Pos.Y, anc.Pos.Z, anc.YawRad*180/math.Pi), px+10, 56, 13, rl.LightGray)
		if anc.Kind == wbAnchorPortal {
			rad := anc.Radius
			if rad <= 0 {
				rad = 1.75
			}
			wbDrawText(fmt.Sprintf("URL  : %s (r=%.2f [,/.])", anc.URL, rad), px+10, 74, 13, rl.Gold)
			wbDrawText("Z or F6: Move Portal to Cursor", px+10, 94, 13, rl.Lime)
		} else if anc.Kind == wbAnchorSpawn {
			wbDrawText("Z or F5: Move Spawn to Cursor", px+10, 84, 13, rl.Lime)
		} else {
			wbDrawText("Z: Move Waypoint to Cursor", px+10, 84, 13, rl.Lime)
		}
		wbDrawText(fmt.Sprintf("[ / ] Cycle (%d/%d) | IJKL/UO: Nudge | R: Rot", a.SelectedAnc+1, len(a.Spec.Anchors)), px+10, 114, 13, rl.Gray)
		wbDrawText("M: Edit Portal URL / Spawn | Del: Remove", px+10, 132, 13, rl.SkyBlue)
		return
	}

	if a.SelectedObj < 0 || a.SelectedObj >= len(a.Spec.Brushes) {
		return
	}
	bObj := a.Spec.Brushes[a.SelectedObj]
	rl.DrawRectangle(px, 12, pw, 146, rl.NewColor(10, 14, 22, 232))
	rl.DrawRectangleLines(px, 12, pw, 146, rl.Gold)
	wbDrawText("SELECTED BRUSH", px+10, 18, 15, rl.Gold)
	wbDrawText(fmt.Sprintf("Name: %s (%s)", bObj.Name, bObj.Kind), px+10, 38, 13, rl.RayWhite)
	wbDrawText(fmt.Sprintf("Pos : (%.2f, %.2f, %.2f)", bObj.Pos.X, bObj.Pos.Y, bObj.Pos.Z), px+10, 56, 13, rl.LightGray)
	wbDrawText(fmt.Sprintf("Sca : (%.2f, %.2f, %.2f) Yaw:%.0f", bObj.Scale.X, bObj.Scale.Y, bObj.Scale.Z, bObj.RotEuler.Y*180/math.Pi), px+10, 74, 13, rl.LightGray)
	wbDrawText(fmt.Sprintf("NoCol:%v [N] | Lua:%v [Y] | Glow:%v [F4]", bObj.NoCollide, bObj.InteractLua, bObj.Emissive), px+10, 92, 13, rl.SkyBlue)
	wbDrawText("Z: Move to Cursor | IJKL/UO: Nudge | Del: Del", px+10, 112, 13, rl.Lime)
	wbDrawText("[/] X | ;/' Y | ,/. Z | \\: Reset Scale", px+10, 130, 13, rl.Gray)
}

func (a *wbBuilderApp) drawHelpOverlay() {
	sw, sh := int32(rl.GetScreenWidth()), int32(rl.GetScreenHeight())
	rl.DrawRectangle(0, 0, sw, sh, rl.NewColor(4, 6, 12, 175))
	mw, mh := int32(760), int32(430)
	mx, my := (sw-mw)/2, (sh-mh)/2
	rl.DrawRectangle(mx, my, mw, mh, rl.NewColor(11, 16, 26, 250))
	rl.DrawRectangleLines(mx, my, mw, mh, rl.SkyBlue)

	wbDrawText("REKTOR87 WORLD BUILDER // CONTROLS & SHORTCUTS", mx+22, my+18, 18, rl.SkyBlue)
	lines := []string{
		"Camera & Selection:",
		"  RMB: Toggle Fly Look | WASD + Q/E: Move (Shift = Fast)",
		"  Tab (or top pills): Switch BRUSH / ANCHOR / SELECT mode",
		"  Middle-Click or Shift+Click: Select nearest Brush or Anchor anytime",
		"Spawn & Portals:",
		"  F5: Set / Move DEFAULT SPAWN to 3D Cursor",
		"  F6: Place PORTAL at 3D Cursor (or move selected PORTAL to Cursor)",
		"  Z : Move any selected Brush, Spawn, Portal, or Waypoint to 3D Cursor",
		"Brushes, Transforms & Export:",
		"  V: Cycle all 17 Brushes | 1-9/0: Quick Brushes | R: Rotate 45 deg",
		"  [ ] X | ; ' Y | , . Z (or Portal Radius) | +/-: Uniform | \\: Reset Scale",
		"  [ ] Cycle Anchors | F4: Emissive Glow | Y: Lua Trigger | Ctrl+5/6/7: Row/Fence/Ring",
		"  T/F3: AI Map Generator | M/F2: world.toml Editor | Enter: Export | F9: Test Run",
	}
	for i, ln := range lines {
		col := rl.RayWhite
		if strings.HasSuffix(ln, ":") {
			col = rl.Gold
		}
		wbDrawText(ln, mx+22, my+52+int32(i*26), 14, col)
	}
	wbDrawText("Press [F1] or [Esc] to close", mx+22, my+mh-30, 14, rl.Lime)
}

func (a *wbBuilderApp) launchLocalTestWorld() {
	if err := a.exportAll(); err != nil {
		a.StatusMsg = "F9 export failed: " + err.Error()
		return
	}
	var srvBin string
	for _, cand := range []string{"./rektor87_server", "rektor87_server"} {
		if _, err := os.Stat(cand); err == nil {
			srvBin = cand
			break
		}
	}
	if srvBin == "" {
		a.StatusMsg = "F9: build rektor87_server first (go build -o rektor87_server ./rektor87_server.go)"
		return
	}
	srvCmd := exec.Command(srvBin, "-addr", "127.0.0.1:7777", "-dir", a.OutDir)
	if err := srvCmd.Start(); err != nil {
		a.StatusMsg = "F9 server start error: " + err.Error()
		return
	}
	var cliBin string
	for _, cand := range []string{"./rektor87_client", "rektor87_client"} {
		if _, err := os.Stat(cand); err == nil {
			cliBin = cand
			break
		}
	}
	if cliBin != "" {
		cliCmd := exec.Command(cliBin, "-server", "127.0.0.1:7777")
		_ = cliCmd.Start()
		a.StatusMsg = "F9: Exported + started rektor87_server & rektor87_client on 127.0.0.1:7777"
	} else {
		a.StatusMsg = "F9: Exported + started rektor87_server on 127.0.0.1:7777 (rektor87_client binary not found)"
	}
}

func (a *wbBuilderApp) drawTOMLMenu() {
	sw, sh := int32(rl.GetScreenWidth()), int32(rl.GetScreenHeight())
	rl.DrawRectangle(0, 0, sw, sh, rl.NewColor(4, 6, 12, 150))
	mw, mh := int32(780), int32(470)
	mx, my := (sw-mw)/2, (sh-mh)/2
	rl.DrawRectangle(mx, my, mw, mh, rl.NewColor(11, 16, 26, 248))
	rl.DrawRectangleLines(mx, my, mw, mh, rl.SkyBlue)
	wbDrawText("WORLD.TOML EDITOR MENU", mx+22, my+16, 20, rl.SkyBlue)

	sp := a.getDefaultSpawn()
	pIdxs := a.portalIndices()
	portalSummary := fmt.Sprintf("%s  [none placed]", a.PortalURL)
	if len(pIdxs) > 0 {
		curP := a.Spec.Anchors[pIdxs[a.TOMLPortalIdx%len(pIdxs)]]
		rad := curP.Radius
		if rad <= 0 {
			rad = 1.75
		}
		portalSummary = fmt.Sprintf("[%d/%d] %s -> %s (r=%.2f) [L/R:Cycle +/-:Rad Tab:Name]", a.TOMLPortalIdx+1, len(pIdxs), curP.Label, curP.URL, rad)
	}

	wpCount := 0
	for _, anc := range a.Spec.Anchors {
		if anc.Kind == wbAnchorWaypoint {
			wpCount++
		}
	}

	items := []string{
		"Title (world.title)      : " + a.Spec.Title,
		"MOTD  (world.motd)       : " + a.Spec.MOTD,
		"Placement (placement_mode): " + a.Spec.PlacementMode + "  [Left/Right or 1]",
		fmt.Sprintf("Horror Mode (horror_mode)  : %v  [Left/Right or 2]", a.Spec.HorrorMode),
		"Radio URL (audio.stream_url): " + a.Spec.RadioURL,
		"Radio Title (audio.title)   : " + a.Spec.RadioTitle,
		fmt.Sprintf("Default Spawn (world.spawn) : [%.2f, %.2f, %.2f]  (NPC waypoints: %d)  [Space = Cursor]", sp.X, sp.Y, sp.Z, wpCount),
		"Portals ([[portals]])       : " + portalSummary,
	}
	for i, line := range items {
		col := rl.RayWhite
		pref := "   "
		if i == a.TOMLField {
			col = rl.Gold
			pref = "-> "
		}
		wbDrawText(pref+line, mx+22, my+56+int32(i*34), 15, col)
	}

	wbDrawText("Up/Down: Field | Type: Edit | Del: Remove Portal | Enter: Export | M/Esc: Close", mx+22, my+mh-34, 14, rl.Lime)
}

func (a *wbBuilderApp) exportAll() error {
	if err := os.MkdirAll(a.OutDir, 0755); err != nil {
		return err
	}
	glbPath := filepath.Join(a.OutDir, a.Spec.EnvFile)
	if err := a.exportGLB(glbPath); err != nil {
		return err
	}
	if err := a.writeWorldTOML(a.Spec.EnvFile); err != nil {
		return err
	}
	if a.Spec.EmitLua {
		luaPath := filepath.Join(a.OutDir, a.Spec.ScriptFile)
		var handlers strings.Builder
		for _, bObj := range a.Spec.Brushes {
			if bObj.InteractLua {
				fmt.Fprintf(&handlers, `    if prop_id == %q then
        world.notify(actor .. " triggered " .. prop_id)
        return
    end
`, bObj.Name)
			}
		}
		starterLua := `function on_tick(dt)
    local x, y, z = world.player_pos()
    world.set_hud(string.format("` + a.Spec.WorldID + ` // %.1f, %.1f, %.1f", x, y, z))
end

function on_interact(prop_id, actor)
` + handlers.String() + `    world.notify(actor .. " interacted with " .. prop_id)
end
`
		if _, err := os.Stat(luaPath); os.IsNotExist(err) {
			_ = os.WriteFile(luaPath, []byte(starterLua), 0644)
		} else if handlers.Len() > 0 {
			if curLua, rErr := os.ReadFile(luaPath); rErr == nil && !strings.Contains(string(curLua), "-- rektor87_world_builder_triggers") {
				appended := string(curLua) + "\n-- rektor87_world_builder_triggers\nlocal _wb_orig_interact = on_interact\nfunction on_interact(prop_id, actor)\n" + handlers.String() + "    if _wb_orig_interact then _wb_orig_interact(prop_id, actor) end\nend\n"
				_ = os.WriteFile(luaPath, []byte(appended), 0644)
			}
		}
	}
	if a.SyncEnvGLB && a.Spec.EnvFile != "environment.glb" {
		if rawGLB, err := os.ReadFile(glbPath); err == nil && len(rawGLB) > 0 {
			_ = os.WriteFile(filepath.Join(a.OutDir, "environment.glb"), rawGLB, 0644)
		}
	}
	return nil
}

func (a *wbBuilderApp) exportGLB(outPath string) error {
	var meshes []wbMeshData
	for _, bObj := range a.Spec.Brushes {
		name := bObj.Name
		if bObj.NoCollide && !strings.HasSuffix(name, "_nocollide") {
			name += "_nocollide"
		}
		matIdx := 0
		if bObj.Emissive {
			matIdx = 1
		}
		startMesh := len(meshes)
		if bObj.Kind == wbBrushPropGLB && bObj.PropFile != "" {
			extMeshes, err := extractGLBMeshesWB(bObj.PropFile, name, bObj.Color)
			if err != nil {
				return fmt.Errorf("prop %s: %w", bObj.Name, err)
			}
			for _, em := range extMeshes {
				em.Position = bObj.Pos
				em.RotationEuler = bObj.RotEuler
				em.Scale = bObj.Scale
				meshes = append(meshes, em)
			}
		} else {
			switch bObj.Kind {
			case wbBrushRamp:
				m := makeUnitRampWB(name, bObj.Color)
				m.Position, m.RotationEuler, m.Scale = bObj.Pos, bObj.RotEuler, bObj.Scale
				meshes = append(meshes, m)
			case wbBrushPrism:
				m := makeUnitPrismWB(name, bObj.Color)
				m.Position, m.RotationEuler, m.Scale = bObj.Pos, bObj.RotEuler, bObj.Scale
				meshes = append(meshes, m)
			case wbBrushArch:
				meshes = append(meshes, makeArchMeshesWB(name, bObj.Color, bObj.Pos, bObj.RotEuler, bObj.Scale)...)
			case wbBrushStairs:
				meshes = append(meshes, makeStairsMeshesWB(name, bObj.Color, bObj.Pos, bObj.RotEuler, bObj.Scale)...)
			case wbBrushCylinder:
				m := makeUnitLatheWB(name, bObj.Color, 16, false)
				m.Position, m.RotationEuler, m.Scale = bObj.Pos, bObj.RotEuler, bObj.Scale
				meshes = append(meshes, m)
			case wbBrushCone:
				m := makeUnitLatheWB(name, bObj.Color, 14, true)
				m.Position, m.RotationEuler, m.Scale = bObj.Pos, bObj.RotEuler, bObj.Scale
				meshes = append(meshes, m)
			case wbBrushPyramid:
				m := makeUnitPyramidWB(name, bObj.Color)
				m.Position, m.RotationEuler, m.Scale = bObj.Pos, bObj.RotEuler, bObj.Scale
				meshes = append(meshes, m)
			case wbBrushBridge:
				meshes = append(meshes, makeBridgeMeshesWB(name, bObj.Color, bObj.Pos, bObj.RotEuler, bObj.Scale)...)
			case wbBrushFence:
				meshes = append(meshes, makeFenceMeshesWB(name, bObj.Color, bObj.Pos, bObj.RotEuler, bObj.Scale)...)
			case wbBrushPlatform:
				meshes = append(meshes, makePlatformMeshesWB(name, bObj.Color, bObj.Pos, bObj.RotEuler, bObj.Scale)...)
			case wbBrushTunnel:
				meshes = append(meshes, makeTunnelMeshesWB(name, bObj.Color, bObj.Pos, bObj.RotEuler, bObj.Scale)...)
			case wbBrushDome:
				m := makeUnitDomeWB(name, bObj.Color)
				m.Position, m.RotationEuler, m.Scale = bObj.Pos, bObj.RotEuler, bObj.Scale
				meshes = append(meshes, m)
			default:
				m := makeUnitBoxWB(name, bObj.Color)
				m.Position, m.RotationEuler, m.Scale = bObj.Pos, bObj.RotEuler, bObj.Scale
				meshes = append(meshes, m)
			}
		}
		for mi := startMesh; mi < len(meshes); mi++ {
			meshes[mi].Material = matIdx
		}
	}

	var anchors []wbAnchorExport
	for _, anc := range a.Spec.Anchors {
		nodeName := string(anc.Kind)
		if anc.Label != "" {
			nodeName += "_" + anc.Label
		}
		anchors = append(anchors, wbAnchorExport{
			Name:     nodeName,
			Position: anc.Pos,
			YawRad:   anc.YawRad,
		})
	}
	return writeWorldGLBFile(outPath, meshes, anchors)
}

func (a *wbBuilderApp) writeWorldTOML(envFile string) error {
	spawn := a.getDefaultSpawn()
	var portals []wbPlacedAnchor
	for _, anc := range a.Spec.Anchors {
		if anc.Kind == wbAnchorPortal {
			portals = append(portals, anc)
		}
	}

	envSHA := ""
	if b, err := os.ReadFile(filepath.Join(a.OutDir, envFile)); err == nil && len(b) > 0 {
		sum := sha256.Sum256(b)
		envSHA = hex.EncodeToString(sum[:])
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, `[world]
title = %q
motd = %q
spawn = [%.2f, %.2f, %.2f]

[assets]
environment = %q
script = %q
`, a.Spec.Title, a.Spec.MOTD, spawn.X, spawn.Y, spawn.Z, envFile, a.Spec.ScriptFile)
	if envSHA != "" {
		fmt.Fprintf(&sb, "environment_sha256 = %q\n", envSHA)
	}

	fmt.Fprintf(&sb, `
[rules]
placement_mode = %q
max_avatar_mb = 24
max_item_mb = 20
horror_mode = %v
admins = []
`, a.Spec.PlacementMode, a.Spec.HorrorMode)

	if strings.TrimSpace(a.Spec.RadioURL) != "" {
		fmt.Fprintf(&sb, "\n[audio]\nstream_url = %q\ntitle = %q\n", a.Spec.RadioURL, a.Spec.RadioTitle)
	}

	for idx, p := range portals {
		urlVal := strings.TrimSpace(p.URL)
		if urlVal == "" {
			urlVal = strings.TrimSpace(a.PortalURL)
		}
		if urlVal == "" {
			urlVal = "127.0.0.1:7777"
		}
		rad := p.Radius
		if rad <= 0 {
			rad = 1.75
		}
		pName := p.Label
		if pName == "" {
			pName = fmt.Sprintf("portal_%d", idx+1)
		}
		fmt.Fprintf(&sb, "\n[[portals]]\nname = %q\nurl = %q\npos = [%.2f, %.2f, %.2f]\nradius = %.2f\n",
			pName, urlVal, p.Pos.X, p.Pos.Y, p.Pos.Z, rad)
	}

	for idx, bObj := range a.Spec.Brushes {
		if bObj.Kind != wbBrushPropGLB || bObj.PropFile == "" {
			continue
		}
		if rawB, err := os.ReadFile(bObj.PropFile); err == nil && len(rawB) > 0 {
			sum := sha256.Sum256(rawB)
			hStr := hex.EncodeToString(sum[:])
			sc := bObj.Scale.X
			if sc <= 0 {
				sc = 1.0
			}
			fmt.Fprintf(&sb, "\n[[props]]\nid = %q\nhash = %q\ntext = %q\npos = [%.2f, %.2f, %.2f]\nyaw = %.1f\nscale = %.2f\n",
				fmt.Sprintf("prop_%d", idx+1), hStr, bObj.Name, bObj.Pos.X, bObj.Pos.Y, bObj.Pos.Z, bObj.RotEuler.Y*180/math.Pi, sc)
		}
	}

	return os.WriteFile(filepath.Join(a.OutDir, "world.toml"), []byte(sb.String()), 0644)
}

func makeUnitBoxWB(name string, c wbRGBA) wbMeshData {
	p := []wbVec3{
		{-0.5, 0, 0.5}, {0.5, 0, 0.5}, {0.5, 1, 0.5}, {-0.5, 1, 0.5},
		{0.5, 0, -0.5}, {-0.5, 0, -0.5}, {-0.5, 1, -0.5}, {0.5, 1, -0.5},
		{-0.5, 1, 0.5}, {0.5, 1, 0.5}, {0.5, 1, -0.5}, {-0.5, 1, -0.5},
		{-0.5, 0, -0.5}, {0.5, 0, -0.5}, {0.5, 0, 0.5}, {-0.5, 0, 0.5},
		{0.5, 0, 0.5}, {0.5, 0, -0.5}, {0.5, 1, -0.5}, {0.5, 1, 0.5},
		{-0.5, 0, -0.5}, {-0.5, 0, 0.5}, {-0.5, 1, 0.5}, {-0.5, 1, -0.5},
	}
	n := []wbVec3{
		{0, 0, 1}, {0, 0, 1}, {0, 0, 1}, {0, 0, 1},
		{0, 0, -1}, {0, 0, -1}, {0, 0, -1}, {0, 0, -1},
		{0, 1, 0}, {0, 1, 0}, {0, 1, 0}, {0, 1, 0},
		{0, -1, 0}, {0, -1, 0}, {0, -1, 0}, {0, -1, 0},
		{1, 0, 0}, {1, 0, 0}, {1, 0, 0}, {1, 0, 0},
		{-1, 0, 0}, {-1, 0, 0}, {-1, 0, 0}, {-1, 0, 0},
	}
	cols := make([]wbRGBA, len(p))
	for i := range cols {
		cols[i] = c
	}
	var idx []uint16
	for face := 0; face < 6; face++ {
		base := uint16(face * 4)
		idx = append(idx, base, base+1, base+2, base, base+2, base+3)
	}
	return wbMeshData{Name: name, Positions: p, Normals: n, Colors: cols, Indices: idx}
}

func makeUnitRampWB(name string, c wbRGBA) wbMeshData {
	p := []wbVec3{
		{-0.5, 0, 0.5}, {0.5, 0, 0.5}, {0.5, 1, -0.5}, {-0.5, 1, -0.5},
		{-0.5, 0, -0.5}, {0.5, 0, -0.5},
	}
	n := []wbVec3{
		{0, 0.707, 0.707}, {0, 0.707, 0.707}, {0, 0.707, 0.707}, {0, 0.707, 0.707},
		{0, 0, -1}, {0, 0, -1},
	}
	cols := make([]wbRGBA, len(p))
	for i := range cols {
		cols[i] = c
	}
	idx := []uint16{
		0, 1, 2, 0, 2, 3,
		3, 2, 5, 3, 5, 4,
		0, 3, 4, 1, 5, 2,
	}
	return wbMeshData{Name: name, Positions: p, Normals: n, Colors: cols, Indices: idx}
}

func writeWorldGLBFile(filename string, meshes []wbMeshData, anchors []wbAnchorExport) error {
	var bin bytes.Buffer
	type bv struct {
		Buffer     int `json:"buffer"`
		ByteOffset int `json:"byteOffset"`
		ByteLength int `json:"byteLength"`
		Target     int `json:"target,omitempty"`
	}
	type acc struct {
		BufferView    int       `json:"bufferView"`
		ByteOffset    int       `json:"byteOffset,omitempty"`
		ComponentType int       `json:"componentType"`
		Count         int       `json:"count"`
		Type          string    `json:"type"`
		Min           []float32 `json:"min,omitempty"`
		Max           []float32 `json:"max,omitempty"`
	}
	type prim struct {
		Attributes map[string]int `json:"attributes"`
		Indices    int            `json:"indices"`
		Material   int            `json:"material"`
	}
	type gMesh struct {
		Name       string `json:"name,omitempty"`
		Primitives []prim `json:"primitives"`
	}
	type gNode struct {
		Name        string    `json:"name,omitempty"`
		Mesh        *int      `json:"mesh,omitempty"`
		Translation []float32 `json:"translation,omitempty"`
		Rotation    []float32 `json:"rotation,omitempty"`
	}

	var bvs []bv
	var accs []acc
	var gMeshes []gMesh
	var gNodes []gNode
	var sceneNodes []int

	pad4 := func(buf *bytes.Buffer, pad byte) {
		for buf.Len()%4 != 0 {
			buf.WriteByte(pad)
		}
	}

	for i, m := range meshes {
		if len(m.Positions) == 0 || len(m.Indices) == 0 || len(m.Positions) > 65535 {
			continue
		}
		sc := m.Scale
		if sc.X == 0 && sc.Y == 0 && sc.Z == 0 {
			sc = wbVec3{1, 1, 1}
		}
		pad4(&bin, 0x00)
		pOff := bin.Len()
		minP := wbVec3{math.MaxFloat32, math.MaxFloat32, math.MaxFloat32}
		maxP := wbVec3{-math.MaxFloat32, -math.MaxFloat32, -math.MaxFloat32}
		for _, p := range m.Positions {
			wp := wbTransformPt(p, m.Position, m.RotationEuler, sc)
			if wp.X < minP.X {
				minP.X = wp.X
			}
			if wp.Y < minP.Y {
				minP.Y = wp.Y
			}
			if wp.Z < minP.Z {
				minP.Z = wp.Z
			}
			if wp.X > maxP.X {
				maxP.X = wp.X
			}
			if wp.Y > maxP.Y {
				maxP.Y = wp.Y
			}
			if wp.Z > maxP.Z {
				maxP.Z = wp.Z
			}
			_ = binary.Write(&bin, binary.LittleEndian, wp.X)
			_ = binary.Write(&bin, binary.LittleEndian, wp.Y)
			_ = binary.Write(&bin, binary.LittleEndian, wp.Z)
		}
		pBV := len(bvs)
		bvs = append(bvs, bv{Buffer: 0, ByteOffset: pOff, ByteLength: bin.Len() - pOff, Target: 34962})
		pAcc := len(accs)
		accs = append(accs, acc{BufferView: pBV, ComponentType: 5126, Count: len(m.Positions), Type: "VEC3", Min: []float32{minP.X, minP.Y, minP.Z}, Max: []float32{maxP.X, maxP.Y, maxP.Z}})

		pad4(&bin, 0x00)
		nOff := bin.Len()
		for idx := range m.Positions {
			n := wbVec3{0, 1, 0}
			if idx < len(m.Normals) {
				n = m.Normals[idx]
			}
			wn := wbNorm3(wbRotVec(n, m.RotationEuler))
			_ = binary.Write(&bin, binary.LittleEndian, wn.X)
			_ = binary.Write(&bin, binary.LittleEndian, wn.Y)
			_ = binary.Write(&bin, binary.LittleEndian, wn.Z)
		}
		nBV := len(bvs)
		bvs = append(bvs, bv{Buffer: 0, ByteOffset: nOff, ByteLength: bin.Len() - nOff, Target: 34962})
		nAcc := len(accs)
		accs = append(accs, acc{BufferView: nBV, ComponentType: 5126, Count: len(m.Positions), Type: "VEC3"})

		pad4(&bin, 0x00)
		cOff := bin.Len()
		for idx := range m.Positions {
			c := wbRGBA{1, 1, 1, 1}
			if idx < len(m.Colors) {
				c = m.Colors[idx]
			}
			_ = binary.Write(&bin, binary.LittleEndian, c.R)
			_ = binary.Write(&bin, binary.LittleEndian, c.G)
			_ = binary.Write(&bin, binary.LittleEndian, c.B)
			_ = binary.Write(&bin, binary.LittleEndian, c.A)
		}
		cBV := len(bvs)
		bvs = append(bvs, bv{Buffer: 0, ByteOffset: cOff, ByteLength: bin.Len() - cOff, Target: 34962})
		cAcc := len(accs)
		accs = append(accs, acc{BufferView: cBV, ComponentType: 5126, Count: len(m.Positions), Type: "VEC4"})

		pad4(&bin, 0x00)
		iOff := bin.Len()
		for _, vIdx := range m.Indices {
			_ = binary.Write(&bin, binary.LittleEndian, vIdx)
		}
		iBV := len(bvs)
		bvs = append(bvs, bv{Buffer: 0, ByteOffset: iOff, ByteLength: bin.Len() - iOff, Target: 34963})
		iAcc := len(accs)
		accs = append(accs, acc{BufferView: iBV, ComponentType: 5123, Count: len(m.Indices), Type: "SCALAR"})

		mIdx := len(gMeshes)
		mName := m.Name
		if mName == "" {
			mName = fmt.Sprintf("mesh_%d", i)
		}
		matID := m.Material
		if matID < 0 || matID > 1 {
			matID = 0
		}
		gMeshes = append(gMeshes, gMesh{
			Name: mName,
			Primitives: []prim{{
				Attributes: map[string]int{"POSITION": pAcc, "NORMAL": nAcc, "COLOR_0": cAcc},
				Indices:    iAcc,
				Material:   matID,
			}},
		})
		nNode := len(gNodes)
		gNodes = append(gNodes, gNode{Name: mName, Mesh: &mIdx})
		sceneNodes = append(sceneNodes, nNode)
	}

	for _, anc := range anchors {
		hy := float64(anc.YawRad) * 0.5
		nNode := len(gNodes)
		gNodes = append(gNodes, gNode{
			Name:        anc.Name,
			Translation: []float32{anc.Position.X, anc.Position.Y, anc.Position.Z},
			Rotation:    []float32{0, float32(math.Sin(hy)), 0, float32(math.Cos(hy))},
		})
		sceneNodes = append(sceneNodes, nNode)
	}

	pad4(&bin, 0x00)

	doc := map[string]any{
		"asset":       map[string]string{"version": "2.0", "generator": "rektor87_world_builder"},
		"scene":       0,
		"scenes":      []any{map[string]any{"nodes": sceneNodes}},
		"nodes":       gNodes,
		"meshes":      gMeshes,
		"accessors":   accs,
		"bufferViews": bvs,
		"buffers":     []any{map[string]any{"byteLength": bin.Len()}},
		"materials": []map[string]any{
			{
				"name":        "VertexColorMat",
				"doubleSided": false,
				"pbrMetallicRoughness": map[string]any{
					"baseColorFactor": []float32{1, 1, 1, 1},
					"metallicFactor":  0.0,
					"roughnessFactor": 0.9,
				},
			},
			{
				"name":           "EmissiveAccentMat",
				"doubleSided":    false,
				"emissiveFactor": []float32{0.35, 0.55, 0.65},
				"pbrMetallicRoughness": map[string]any{
					"baseColorFactor": []float32{1, 1, 1, 1},
					"metallicFactor":  0.1,
					"roughnessFactor": 0.4,
				},
			},
		},
	}

	jRaw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	var jBuf bytes.Buffer
	jBuf.Write(jRaw)
	pad4(&jBuf, 0x20)

	totalLen := uint32(12 + 8 + jBuf.Len() + 8 + bin.Len())
	var out bytes.Buffer
	out.Grow(int(totalLen))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0x46546C67))
	_ = binary.Write(&out, binary.LittleEndian, uint32(2))
	_ = binary.Write(&out, binary.LittleEndian, totalLen)
	_ = binary.Write(&out, binary.LittleEndian, uint32(jBuf.Len()))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0x4E4F534A))
	out.Write(jBuf.Bytes())
	_ = binary.Write(&out, binary.LittleEndian, uint32(bin.Len()))
	_ = binary.Write(&out, binary.LittleEndian, uint32(0x004E4942))
	out.Write(bin.Bytes())
	return os.WriteFile(filename, out.Bytes(), 0644)
}

func extractGLBMeshesWB(glbPath string, namePrefix string, fallback wbRGBA) ([]wbMeshData, error) {
	raw, err := os.ReadFile(glbPath)
	if err != nil || len(raw) < 20 || binary.LittleEndian.Uint32(raw[0:4]) != 0x46546C67 {
		return nil, fmt.Errorf("invalid glb %q", glbPath)
	}
	var jBytes, bBytes []byte
	off := 12
	for off+8 <= len(raw) {
		cLen := int(binary.LittleEndian.Uint32(raw[off : off+4]))
		cTyp := binary.LittleEndian.Uint32(raw[off+4 : off+8])
		off += 8
		if off+cLen > len(raw) {
			break
		}
		if cTyp == 0x4E4F534A {
			jBytes = raw[off : off+cLen]
		} else if cTyp == 0x004E4942 {
			bBytes = raw[off : off+cLen]
		}
		off += cLen
	}
	var doc struct {
		Nodes []struct {
			Name        string    `json:"name"`
			Mesh        *int      `json:"mesh"`
			Children    []int     `json:"children"`
			Translation []float32 `json:"translation"`
			Rotation    []float32 `json:"rotation"`
			Scale       []float32 `json:"scale"`
		} `json:"nodes"`
		Meshes []struct {
			Name       string `json:"name"`
			Primitives []struct {
				Attributes map[string]int `json:"attributes"`
				Indices    *int           `json:"indices"`
			} `json:"primitives"`
		} `json:"meshes"`
		Accessors []struct {
			BufferView    *int   `json:"bufferView"`
			ByteOffset    int    `json:"byteOffset"`
			ComponentType int    `json:"componentType"`
			Count         int    `json:"count"`
		} `json:"accessors"`
		BufferViews []struct {
			ByteOffset int `json:"byteOffset"`
			ByteStride int `json:"byteStride"`
		} `json:"bufferViews"`
	}
	if err := json.Unmarshal(jBytes, &doc); err != nil {
		return nil, err
	}
	var out []wbMeshData
	for mIdx, gm := range doc.Meshes {
		for pIdx, pr := range gm.Primitives {
			pAcc, ok := pr.Attributes["POSITION"]
			if !ok || pAcc < 0 || pAcc >= len(doc.Accessors) {
				continue
			}
			acc := doc.Accessors[pAcc]
			if acc.BufferView == nil || *acc.BufferView < 0 || *acc.BufferView >= len(doc.BufferViews) {
				continue
			}
			bv := doc.BufferViews[*acc.BufferView]
			stride := bv.ByteStride
			if stride == 0 {
				stride = 12
			}
			var pos []wbVec3
			for i := 0; i < acc.Count; i++ {
				o := bv.ByteOffset + acc.ByteOffset + i*stride
				if o+12 > len(bBytes) {
					break
				}
				pos = append(pos, wbVec3{
					math.Float32frombits(binary.LittleEndian.Uint32(bBytes[o : o+4])),
					math.Float32frombits(binary.LittleEndian.Uint32(bBytes[o+4 : o+8])),
					math.Float32frombits(binary.LittleEndian.Uint32(bBytes[o+8 : o+12])),
				})
			}
			if len(pos) == 0 || len(pos) > 65535 {
				continue
			}
			var idx []uint16
			if pr.Indices != nil && *pr.Indices >= 0 && *pr.Indices < len(doc.Accessors) {
				iAcc := doc.Accessors[*pr.Indices]
				if iAcc.BufferView != nil && *iAcc.BufferView >= 0 && *iAcc.BufferView < len(doc.BufferViews) {
					ibv := doc.BufferViews[*iAcc.BufferView]
					for i := 0; i < iAcc.Count; i++ {
						if iAcc.ComponentType == 5123 {
							o := ibv.ByteOffset + iAcc.ByteOffset + i*2
							if o+2 <= len(bBytes) {
								idx = append(idx, binary.LittleEndian.Uint16(bBytes[o:o+2]))
							}
						} else if iAcc.ComponentType == 5125 {
							o := ibv.ByteOffset + iAcc.ByteOffset + i*4
							if o+4 <= len(bBytes) {
								v32 := binary.LittleEndian.Uint32(bBytes[o : o+4])
								if v32 <= 65535 {
									idx = append(idx, uint16(v32))
								}
							}
						}
					}
				}
			}
			if len(idx) == 0 {
				for v := 0; v < len(pos); v++ {
					idx = append(idx, uint16(v))
				}
			}
			cols := make([]wbRGBA, len(pos))
			norms := make([]wbVec3, len(pos))
			for i := range pos {
				cols[i] = fallback
				norms[i] = wbVec3{0, 1, 0}
			}
			nm := gm.Name
			if nm == "" {
				nm = fmt.Sprintf("m%d_p%d", mIdx, pIdx)
			}
			out = append(out, wbMeshData{
				Name:      namePrefix + "_" + nm,
				Positions: pos,
				Normals:   norms,
				Colors:    cols,
				Indices:   idx,
				Scale:     wbVec3{1, 1, 1},
			})
		}
	}
	return out, nil
}

func wbTransformPt(p, pos, rot, sc wbVec3) wbVec3 {
	v := wbVec3{p.X * sc.X, p.Y * sc.Y, p.Z * sc.Z}
	v = wbRotVec(v, rot)
	return wbVec3{v.X + pos.X, v.Y + pos.Y, v.Z + pos.Z}
}

func wbRotVec(v, rot wbVec3) wbVec3 {
	cx, sx := float32(math.Cos(float64(rot.X))), float32(math.Sin(float64(rot.X)))
	y1, z1 := v.Y*cx-v.Z*sx, v.Y*sx+v.Z*cx
	cy, sy := float32(math.Cos(float64(rot.Y))), float32(math.Sin(float64(rot.Y)))
	x2, z2 := v.X*cy+z1*sy, -v.X*sy+z1*cy
	cz, sz := float32(math.Cos(float64(rot.Z))), float32(math.Sin(float64(rot.Z)))
	return wbVec3{x2*cz - y1*sz, x2*sz + y1*cz, z2}
}

func wbNorm3(v wbVec3) wbVec3 {
	l := float32(math.Sqrt(float64(v.X*v.X + v.Y*v.Y + v.Z*v.Z)))
	if l < 1e-6 {
		return wbVec3{0, 1, 0}
	}
	return wbVec3{v.X / l, v.Y / l, v.Z / l}
}

func clampF32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func toRLCol(c wbRGBA) rl.Color {
	cl := func(x float32) uint8 {
		if x < 0 {
			return 0
		}
		if x > 1 {
			return 255
		}
		return uint8(x * 255)
	}
	return rl.NewColor(cl(c.R), cl(c.G), cl(c.B), cl(c.A))
}

func makeUnitPrismWB(name string, c wbRGBA) wbMeshData {
	// Hexagonal prism with radius 0.5 in X/Z and height 1.0 in Y [0..1]
	const sides = 6
	var pos, norms []wbVec3
	var cols []wbRGBA
	var idx []uint16

	// Side quads
	for s := 0; s < sides; s++ {
		a0 := float64(s) * (2.0 * math.Pi / float64(sides))
		a1 := float64(s+1) * (2.0 * math.Pi / float64(sides))
		x0, z0 := float32(math.Cos(a0)*0.5), float32(math.Sin(a0)*0.5)
		x1, z1 := float32(math.Cos(a1)*0.5), float32(math.Sin(a1)*0.5)
		midA := (a0 + a1) * 0.5
		n := wbNorm3(wbVec3{float32(math.Cos(midA)), 0, float32(math.Sin(midA))})
		base := uint16(len(pos))
		pos = append(pos,
			wbVec3{x0, 0, z0}, wbVec3{x1, 0, z1}, wbVec3{x1, 1, z1}, wbVec3{x0, 1, z0},
		)
		for k := 0; k < 4; k++ {
			norms = append(norms, n)
			cols = append(cols, c)
		}
		idx = append(idx, base, base+1, base+2, base, base+2, base+3)
	}

	// Top cap
	topCenterIdx := uint16(len(pos))
	pos = append(pos, wbVec3{0, 1, 0})
	norms = append(norms, wbVec3{0, 1, 0})
	cols = append(cols, c)
	for s := 0; s < sides; s++ {
		a := float64(s) * (2.0 * math.Pi / float64(sides))
		pos = append(pos, wbVec3{float32(math.Cos(a) * 0.5), 1, float32(math.Sin(a) * 0.5)})
		norms = append(norms, wbVec3{0, 1, 0})
		cols = append(cols, c)
	}
	for s := 0; s < sides; s++ {
		v1 := topCenterIdx + 1 + uint16(s)
		v2 := topCenterIdx + 1 + uint16((s+1)%sides)
		idx = append(idx, topCenterIdx, v1, v2)
	}

	return wbMeshData{Name: name, Positions: pos, Normals: norms, Colors: cols, Indices: idx}
}

func makeArchMeshesWB(name string, c wbRGBA, pos, rot, sc wbVec3) []wbMeshData {
	postW := sc.X * 0.22
	postH := sc.Y * 0.80
	lintelH := sc.Y * 0.20
	xOff := sc.X * 0.39

	left := makeUnitBoxWB(name+"_left", c)
	left.Position = wbTransformPt(wbVec3{-xOff, 0, 0}, pos, rot, wbVec3{1, 1, 1})
	left.RotationEuler = rot
	left.Scale = wbVec3{postW, postH, sc.Z}

	right := makeUnitBoxWB(name+"_right", c)
	right.Position = wbTransformPt(wbVec3{xOff, 0, 0}, pos, rot, wbVec3{1, 1, 1})
	right.RotationEuler = rot
	right.Scale = wbVec3{postW, postH, sc.Z}

	top := makeUnitBoxWB(name+"_lintel", c)
	top.Position = wbTransformPt(wbVec3{0, postH, 0}, pos, rot, wbVec3{1, 1, 1})
	top.RotationEuler = rot
	top.Scale = wbVec3{sc.X, lintelH, sc.Z}

	return []wbMeshData{left, right, top}
}

func makeStairsMeshesWB(name string, c wbRGBA, pos, rot, sc wbVec3) []wbMeshData {
	const steps = 4
	out := make([]wbMeshData, 0, steps)
	szZ := sc.Z / float32(steps)
	for sIdx := 0; sIdx < steps; sIdx++ {
		frac := float32(sIdx+1) / float32(steps)
		stepH := sc.Y * frac
		zLocal := sc.Z*0.5 - (float32(sIdx)+0.5)*szZ
		st := makeUnitBoxWB(fmt.Sprintf("%s_step_%d", name, sIdx), c)
		st.Position = wbTransformPt(wbVec3{0, 0, zLocal}, pos, rot, wbVec3{1, 1, 1})
		st.RotationEuler = rot
		st.Scale = wbVec3{sc.X, stepH, szZ}
		out = append(out, st)
	}
	return out
}

func (a *wbBuilderApp) handleAIMenuInput() {
	if rl.IsKeyPressed(rl.KeyEscape) || rl.IsKeyPressed(rl.KeyF3) {
		a.AIMenuOpen = false
		a.StatusMsg = "Closed AI Map Agent"
		return
	}

	// Quick starter prompt presets with F5-F8 while AI prompt menu is open
	if rl.IsKeyPressed(rl.KeyF5) {
		a.AIPrompt = "build a multi-level cyber plaza with 2 ramps, 4 glowing pillars, and a central platform"
	} else if rl.IsKeyPressed(rl.KeyF6) {
		a.AIPrompt = "build an entrance gateway arch with a portal anchor and side cover walls"
	} else if rl.IsKeyPressed(rl.KeyF7) {
		a.AIPrompt = "build a rooftop parkour stair and platform course with a 4-point NPC patrol loop"
	} else if rl.IsKeyPressed(rl.KeyF8) {
		a.AIPrompt = "build a dark retro-futuristic ruin ring with tall pillars and low barricade walls"
	}

	modHeld := rl.IsKeyDown(rl.KeyLeftControl) || rl.IsKeyDown(rl.KeyRightControl) || rl.IsKeyDown(rl.KeyLeftAlt) || rl.IsKeyDown(rl.KeyRightAlt)
	for {
		ch := rl.GetCharPressed()
		if ch == 0 {
			break
		}
		if !modHeld && ch >= 32 && ch <= 126 {
			a.AIPrompt += string(rune(ch))
		}
	}
	if (rl.IsKeyPressed(rl.KeyBackspace) || rl.IsKeyPressedRepeat(rl.KeyBackspace)) && len(a.AIPrompt) > 0 {
		a.AIPrompt = a.AIPrompt[:len(a.AIPrompt)-1]
	}

	if rl.IsKeyPressed(rl.KeyEnter) {
		if a.AIBusy {
			a.StatusMsg = "AI Map Agent is already generating..."
			return
		}
		prompt := strings.TrimSpace(a.AIPrompt)
		if prompt == "" {
			a.StatusMsg = "Enter a map description first"
			return
		}
		a.startAIMapGeneration(prompt)
	}
}

func (a *wbBuilderApp) drawAIMenu() {
	sw, sh := int32(rl.GetScreenWidth()), int32(rl.GetScreenHeight())
	rl.DrawRectangle(0, 0, sw, sh, rl.NewColor(4, 6, 12, 165))
	mw, mh := int32(820), int32(310)
	mx, my := (sw-mw)/2, (sh-mh)/2
	rl.DrawRectangle(mx, my, mw, mh, rl.NewColor(11, 16, 26, 250))
	rl.DrawRectangleLines(mx, my, mw, mh, rl.SkyBlue)

	wbDrawText("AI MAP GENERATOR AGENT (llama.cpp)", mx+22, my+16, 20, rl.SkyBlue)
	wbDrawText(fmt.Sprintf("Endpoint: %s | Origin Cursor: (%.1f, %.1f, %.1f)", a.LLMURL, a.CursorPos.X, a.CursorPos.Y, a.CursorPos.Z), mx+22, my+46, 14, rl.LightGray)

	rl.DrawRectangle(mx+22, my+78, mw-44, 68, rl.NewColor(18, 25, 38, 255))
	rl.DrawRectangleLines(mx+22, my+78, mw-44, 68, rl.Gold)

	disp := a.AIPrompt
	if len(disp) > 84 {
		disp = "..." + disp[len(disp)-81:]
	}
	wbDrawText("> "+disp+"_", mx+32, my+102, 16, rl.RayWhite)

	stateLine := "Ready — type a layout prompt and press Enter to generate brushes & anchors"
	stateCol := rl.Lime
	if a.AIBusy {
		stateLine = "Generating world geometry from local LLM... (viewport stays live)"
		stateCol = rl.Gold
	}
	wbDrawText(stateLine, mx+22, my+162, 15, stateCol)
	wbDrawText("F5: Cyber Plaza | F6: Portal Gate | F7: Parkour + NPC Loop | F8: Dark Ruins", mx+22, my+196, 14, rl.Gray)
	wbDrawText("Generates valid rektor87 .glb brushes (box/deck/pillar/ramp/wall/prism/arch/stairs)", mx+22, my+222, 14, rl.Gray)
	wbDrawText("Enter: Generate | Ctrl+Z (after close): Undo AI batch | Esc: Close", mx+22, my+mh-34, 14, rl.SkyBlue)
}

func (a *wbBuilderApp) startAIMapGeneration(userPrompt string) {
	a.AIBusy = true
	a.StatusMsg = "AI Map Agent: querying " + a.LLMURL + "..."
	origin := a.CursorPos
	gridSz := a.Spec.GridSize
	defaultPortalURL := a.PortalURL
	if strings.TrimSpace(defaultPortalURL) == "" {
		defaultPortalURL = "127.0.0.1:7777"
	}
	var propNames []string
	for _, p := range a.Props {
		propNames = append(propNames, p.Name)
	}
	existingCount := len(a.Spec.Brushes)
	llmURL := a.LLMURL
	llmModel := a.LLMModel
	timeout := a.LLMTimeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	ch := a.AIResultCh

	go func() {
		propHint := "none"
		if len(propNames) > 0 {
			propHint = strings.Join(propNames, ", ")
		}
		sysPrompt := fmt.Sprintf(`You are a 3D level-design generator for rektor87 (a retro-futuristic low-poly 3D world).
Generate a compact, walkable 3D layout centered near origin (%.1f, %.1f, %.1f) within world bounds [-%.0f, %.0f].
Existing brush count: %d. Available local prop_glb names: %s.

Respond ONLY with valid JSON matching this exact schema (no markdown fences, no commentary):
{
  "summary": "short description",
  "brushes": [
    {
      "name": "snake_case_id",
      "kind": "box|deck|pillar|ramp|wall|prism|arch|stairs|prop_glb",
      "prop_file": "",
      "no_collide": false,
      "pos": {"X": 0, "Y": 0, "Z": 0},
      "rot_euler": {"X": 0, "Y": 0, "Z": 0},
      "scale": {"X": 2, "Y": 2, "Z": 2},
      "color": {"R": 0.15, "G": 0.85, "B": 0.95, "A": 1.0}
    }
  ],
  "anchors": [
    {
      "kind": "PORTAL|NPC_WAYPOINT",
      "label": "short_label",
      "url": "%s",
      "radius": 1.75,
      "pos": {"X": 0, "Y": 0, "Z": 0},
      "yaw_rad": 0
    }
  ]
}
Rules:
- Keep Y >= 0 for ground-level structures; stack upper decks cleanly on top of lower heights.
- Use 4 to 18 brushes per request so structures are cohesive, aligned on integer/0.5 coordinates, and easy to walk or fly through.
- Use dark slate/indigo bases with cyan (0.15,0.85,0.95), gold (0.95,0.72,0.20), or magenta (0.88,0.24,0.56) accents.
- Only include SPAWN anchors if explicitly requested.`, origin.X, origin.Y, origin.Z, gridSz*0.5, gridSz*0.5, existingCount, propHint, defaultPortalURL)

		reqBody := map[string]any{
			"model": llmModel,
			"messages": []map[string]string{
				{"role": "system", "content": sysPrompt},
				{"role": "user", "content": userPrompt},
			},
			"temperature": 0.45,
			"max_tokens":  1200,
		}
		rawReq, err := json.Marshal(reqBody)
		if err != nil {
			ch <- wbAIResult{Err: err}
			return
		}

		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, llmURL, bytes.NewReader(rawReq))
		if err != nil {
			ch <- wbAIResult{Err: err}
			return
		}
		httpReq.Header.Set("Content-Type", "application/json")

		client := &http.Client{Timeout: timeout}
		resp, err := client.Do(httpReq)
		if err != nil {
			ch <- wbAIResult{Err: fmt.Errorf("LLM request failed: %w", err)}
			return
		}
		defer resp.Body.Close()

		bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if err != nil {
			ch <- wbAIResult{Err: err}
			return
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			ch <- wbAIResult{Err: fmt.Errorf("LLM HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))}
			return
		}

		var chatResp struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(bodyBytes, &chatResp); err != nil {
			ch <- wbAIResult{Err: fmt.Errorf("invalid LLM response JSON: %w", err)}
			return
		}
		if len(chatResp.Choices) == 0 {
			ch <- wbAIResult{Err: fmt.Errorf("LLM returned no choices")}
			return
		}

		content := extractJSONObjectWB(chatResp.Choices[0].Message.Content)
		var prop wbAIProposal
		if err := json.Unmarshal([]byte(content), &prop); err != nil {
			ch <- wbAIResult{Err: fmt.Errorf("could not parse map JSON from LLM: %w", err)}
			return
		}
		ch <- wbAIResult{Proposal: prop}
	}()
}

func extractJSONObjectWB(raw string) string {
	s := strings.TrimSpace(raw)
	// Strip <think>...</think> blocks if using reasoning models like Qwen 3.5
	if endThink := strings.LastIndex(s, "</think>"); endThink >= 0 {
		s = strings.TrimSpace(s[endThink+len("</think>"):])
	}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start >= 0 && end > start {
		return s[start : end+1]
	}
	return s
}

func (a *wbBuilderApp) pollAIResult() {
	select {
	case res := <-a.AIResultCh:
		a.AIBusy = false
		if res.Err != nil {
			a.StatusMsg = "AI error: " + res.Err.Error()
			return
		}
		a.applyAIProposal(res.Proposal)
	default:
	}
}

func (a *wbBuilderApp) applyAIProposal(prop wbAIProposal) {
	if len(prop.Brushes) == 0 && len(prop.Anchors) == 0 {
		a.StatusMsg = "AI Map Agent returned 0 items"
		return
	}
	a.pushUndo()

	validKinds := map[wbBrushKind]bool{
		wbBrushBox: true, wbBrushDeck: true, wbBrushPillar: true, wbBrushRamp: true,
		wbBrushWall: true, wbBrushPrism: true, wbBrushArch: true, wbBrushStairs: true,
		wbBrushCylinder: true, wbBrushCone: true, wbBrushPyramid: true, wbBrushBridge: true,
		wbBrushFence: true, wbBrushPlatform: true, wbBrushTunnel: true, wbBrushDome: true,
		wbBrushPropGLB: true,
	}

	addedBrushes := 0
	for _, bObj := range prop.Brushes {
		if !validKinds[bObj.Kind] {
			bObj.Kind = wbBrushBox
		}
		if bObj.Kind == wbBrushPropGLB {
			pa := a.findProp(bObj.PropFile)
			if pa == nil && bObj.Name != "" {
				pa = a.findProp(bObj.Name + ".glb")
			}
			if pa != nil {
				bObj.PropFile = pa.Path
			} else {
				bObj.Kind = wbBrushBox
				bObj.PropFile = ""
			}
		}
		bObj.ID = a.Spec.NextID
		a.Spec.NextID++
		sanName := wbSanitizeID(bObj.Name)
		if sanName == "" {
			sanName = fmt.Sprintf("ai_%s_%d", bObj.Kind, bObj.ID)
		} else {
			sanName = fmt.Sprintf("%s_%d", sanName, bObj.ID)
		}
		bObj.Name = sanName
		if bObj.Pos.Y < 0 {
			bObj.Pos.Y = 0
		}
		if bObj.Scale.X <= 0 {
			bObj.Scale.X = 2.0
		}
		if bObj.Scale.Y <= 0 {
			bObj.Scale.Y = 2.0
		}
		if bObj.Scale.Z <= 0 {
			bObj.Scale.Z = 2.0
		}
		bObj.Scale.X = clampAxisScale(bObj.Scale.X)
		bObj.Scale.Y = clampAxisScale(bObj.Scale.Y)
		bObj.Scale.Z = clampAxisScale(bObj.Scale.Z)
		if bObj.Color.A <= 0 {
			bObj.Color.A = 1.0
		}
		if bObj.Color.R == 0 && bObj.Color.G == 0 && bObj.Color.B == 0 {
			bObj.Color = wbPalette[a.PaletteIdx]
		}
		a.Spec.Brushes = append(a.Spec.Brushes, bObj)
		a.SelectedObj = len(a.Spec.Brushes) - 1
		addedBrushes++
	}

	addedAnchors := 0
	for _, anc := range prop.Anchors {
		switch anc.Kind {
		case wbAnchorSpawn, wbAnchorPortal, wbAnchorWaypoint:
		default:
			anc.Kind = wbAnchorWaypoint
		}
		anc.ID = a.Spec.NextID
		a.Spec.NextID++
		anc.Label = wbSanitizeID(anc.Label)
		if anc.Label == "" {
			anc.Label = fmt.Sprintf("ai_%d", anc.ID)
		}
		if anc.Kind == wbAnchorPortal {
			if strings.TrimSpace(anc.URL) == "" {
				anc.URL = a.PortalURL
			}
			if anc.Radius <= 0 {
				anc.Radius = 1.75
			}
		}
		if anc.Pos.Y < 0 {
			anc.Pos.Y = 0
		}
		a.Spec.Anchors = append(a.Spec.Anchors, anc)
		a.SelectedAnc = len(a.Spec.Anchors) - 1
		addedAnchors++
	}

	a.focusCameraOnRecentItems(addedBrushes, addedAnchors)
	specPath := filepath.Join(a.OutDir, a.Spec.WorldID+".spec.json")
	if saveErr := a.saveSpecFile(specPath); saveErr == nil {
		_ = a.writeWorldTOML(a.Spec.EnvFile)
	}
	a.AIMenuOpen = false
	sum := strings.TrimSpace(prop.Summary)
	if sum == "" {
		sum = "AI generated layout"
	}
	a.StatusMsg = fmt.Sprintf("AI (%s): loaded +%d brushes, +%d anchors (Ctrl+Z to undo)", sum, addedBrushes, addedAnchors)
}

func (a *wbBuilderApp) focusCameraOnRecentItems(addedBrushes, addedAnchors int) {
	var minP, maxP wbVec3
	first := true
	includePt := func(pt wbVec3) {
		if first {
			minP, maxP = pt, pt
			first = false
			return
		}
		if pt.X < minP.X {
			minP.X = pt.X
		}
		if pt.Y < minP.Y {
			minP.Y = pt.Y
		}
		if pt.Z < minP.Z {
			minP.Z = pt.Z
		}
		if pt.X > maxP.X {
			maxP.X = pt.X
		}
		if pt.Y > maxP.Y {
			maxP.Y = pt.Y
		}
		if pt.Z > maxP.Z {
			maxP.Z = pt.Z
		}
	}

	if addedBrushes > 0 && addedBrushes <= len(a.Spec.Brushes) {
		for _, bObj := range a.Spec.Brushes[len(a.Spec.Brushes)-addedBrushes:] {
			includePt(bObj.Pos)
		}
	}
	if addedAnchors > 0 && addedAnchors <= len(a.Spec.Anchors) {
		for _, anc := range a.Spec.Anchors[len(a.Spec.Anchors)-addedAnchors:] {
			includePt(anc.Pos)
		}
	}
	if first {
		return
	}

	cx := (minP.X + maxP.X) * 0.5
	cy := (minP.Y + maxP.Y) * 0.5
	cz := (minP.Z + maxP.Z) * 0.5
	spanX := maxP.X - minP.X
	spanZ := maxP.Z - minP.Z
	dist := float32(math.Max(10.0, math.Max(float64(spanX), float64(spanZ))*1.25+6.0))

	fwd := rl.NewVector3(
		float32(math.Cos(float64(a.Pitch))*math.Sin(float64(a.Yaw))),
		float32(math.Sin(float64(a.Pitch))),
		float32(math.Cos(float64(a.Pitch))*math.Cos(float64(a.Yaw))),
	)
	focusPt := rl.NewVector3(cx, cy+1.5, cz)
	a.Cam.Position = rl.Vector3Subtract(focusPt, rl.Vector3Scale(fwd, dist))
	if a.Cam.Position.Y < 1.5 {
		a.Cam.Position.Y = 1.5
	}
	a.Cam.Target = focusPt
}

func makeUnitLatheWB(name string, c wbRGBA, sides int, cone bool) wbMeshData {
	if sides < 3 {
		sides = 8
	}
	var pos, norms []wbVec3
	var cols []wbRGBA
	var idx []uint16

	topR := float32(0.5)
	if cone {
		topR = 0.02
	}

	for s := 0; s < sides; s++ {
		a0 := float64(s) * (2.0 * math.Pi / float64(sides))
		a1 := float64(s+1) * (2.0 * math.Pi / float64(sides))
		x0b, z0b := float32(math.Cos(a0)*0.5), float32(math.Sin(a0)*0.5)
		x1b, z1b := float32(math.Cos(a1)*0.5), float32(math.Sin(a1)*0.5)
		x0t, z0t := float32(math.Cos(a0)*float64(topR)), float32(math.Sin(a0)*float64(topR))
		x1t, z1t := float32(math.Cos(a1)*float64(topR)), float32(math.Sin(a1)*float64(topR))
		midA := (a0 + a1) * 0.5
		n := wbNorm3(wbVec3{float32(math.Cos(midA)), 0.15, float32(math.Sin(midA))})
		base := uint16(len(pos))
		pos = append(pos,
			wbVec3{x0b, 0, z0b}, wbVec3{x1b, 0, z1b}, wbVec3{x1t, 1, z1t}, wbVec3{x0t, 1, z0t},
		)
		for k := 0; k < 4; k++ {
			norms = append(norms, n)
			cols = append(cols, c)
		}
		idx = append(idx, base, base+1, base+2, base, base+2, base+3)
	}

	if !cone {
		topCenterIdx := uint16(len(pos))
		pos = append(pos, wbVec3{0, 1, 0})
		norms = append(norms, wbVec3{0, 1, 0})
		cols = append(cols, c)
		for s := 0; s < sides; s++ {
			a := float64(s) * (2.0 * math.Pi / float64(sides))
			pos = append(pos, wbVec3{float32(math.Cos(a) * 0.5), 1, float32(math.Sin(a) * 0.5)})
			norms = append(norms, wbVec3{0, 1, 0})
			cols = append(cols, c)
		}
		for s := 0; s < sides; s++ {
			v1 := topCenterIdx + 1 + uint16(s)
			v2 := topCenterIdx + 1 + uint16((s+1)%sides)
			idx = append(idx, topCenterIdx, v1, v2)
		}
	}

	return wbMeshData{Name: name, Positions: pos, Normals: norms, Colors: cols, Indices: idx}
}

func makeUnitPyramidWB(name string, c wbRGBA) wbMeshData {
	p := []wbVec3{
		{-0.5, 0, 0.5}, {0.5, 0, 0.5}, {0.5, 0, -0.5}, {-0.5, 0, -0.5},
		{0, 1, 0},
	}
	n := []wbVec3{
		{-0.5, 0.5, 0.5}, {0.5, 0.5, 0.5}, {0.5, 0.5, -0.5}, {-0.5, 0.5, -0.5},
		{0, 1, 0},
	}
	cols := make([]wbRGBA, len(p))
	for i := range cols {
		cols[i] = c
	}
	idx := []uint16{
		0, 1, 4,
		1, 2, 4,
		2, 3, 4,
		3, 0, 4,
		0, 3, 2, 0, 2, 1,
	}
	return wbMeshData{Name: name, Positions: p, Normals: n, Colors: cols, Indices: idx}
}

func makeUnitDomeWB(name string, c wbRGBA) wbMeshData {
	const rings = 3
	const segs = 10
	var pos, norms []wbVec3
	var cols []wbRGBA
	var idx []uint16

	for r := 0; r < rings; r++ {
		t0 := float64(r) / float64(rings) * (math.Pi * 0.5)
		t1 := float64(r+1) / float64(rings) * (math.Pi * 0.5)
		y0, r0 := float32(math.Sin(t0)), float32(math.Cos(t0)*0.5)
		y1, r1 := float32(math.Sin(t1)), float32(math.Cos(t1)*0.5)
		for s := 0; s < segs; s++ {
			a0 := float64(s) * (2.0 * math.Pi / float64(segs))
			a1 := float64(s+1) * (2.0 * math.Pi / float64(segs))
			ca0, sa0 := float32(math.Cos(a0)), float32(math.Sin(a0))
			ca1, sa1 := float32(math.Cos(a1)), float32(math.Sin(a1))
			base := uint16(len(pos))
			pos = append(pos,
				wbVec3{ca0 * r0, y0, sa0 * r0},
				wbVec3{ca1 * r0, y0, sa1 * r0},
				wbVec3{ca1 * r1, y1, sa1 * r1},
				wbVec3{ca0 * r1, y1, sa0 * r1},
			)
			for k := 0; k < 4; k++ {
				norms = append(norms, wbNorm3(wbVec3{ca0, 0.7, sa0}))
				cols = append(cols, c)
			}
			idx = append(idx, base, base+1, base+2, base, base+2, base+3)
		}
	}
	return wbMeshData{Name: name, Positions: pos, Normals: norms, Colors: cols, Indices: idx}
}

func makeBridgeMeshesWB(name string, c wbRGBA, pos, rot, sc wbVec3) []wbMeshData {
	deckH := sc.Y * 0.35
	railH := sc.Y * 0.35
	railZ := sc.Z * 0.42
	mainDeck := makeUnitBoxWB(name+"_deck", c)
	mainDeck.Position = pos
	mainDeck.RotationEuler = rot
	mainDeck.Scale = wbVec3{sc.X, deckH, sc.Z}

	railA := makeUnitBoxWB(name+"_rail_a", c)
	railA.Position = wbTransformPt(wbVec3{0, deckH, railZ}, pos, rot, wbVec3{1, 1, 1})
	railA.RotationEuler = rot
	railA.Scale = wbVec3{sc.X, railH, 0.2}

	railB := makeUnitBoxWB(name+"_rail_b", c)
	railB.Position = wbTransformPt(wbVec3{0, deckH, -railZ}, pos, rot, wbVec3{1, 1, 1})
	railB.RotationEuler = rot
	railB.Scale = wbVec3{sc.X, railH, 0.2}

	return []wbMeshData{mainDeck, railA, railB}
}

func makeFenceMeshesWB(name string, c wbRGBA, pos, rot, sc wbVec3) []wbMeshData {
	postW := float32(0.22)
	xOff := sc.X * 0.45
	left := makeUnitBoxWB(name+"_post_l", c)
	left.Position = wbTransformPt(wbVec3{-xOff, 0, 0}, pos, rot, wbVec3{1, 1, 1})
	left.RotationEuler = rot
	left.Scale = wbVec3{postW, sc.Y, sc.Z * 1.3}

	right := makeUnitBoxWB(name+"_post_r", c)
	right.Position = wbTransformPt(wbVec3{xOff, 0, 0}, pos, rot, wbVec3{1, 1, 1})
	right.RotationEuler = rot
	right.Scale = wbVec3{postW, sc.Y, sc.Z * 1.3}

	barTop := makeUnitBoxWB(name+"_bar_top", c)
	barTop.Position = wbTransformPt(wbVec3{0, sc.Y * 0.72, 0}, pos, rot, wbVec3{1, 1, 1})
	barTop.RotationEuler = rot
	barTop.Scale = wbVec3{sc.X, sc.Y * 0.16, sc.Z}

	barMid := makeUnitBoxWB(name+"_bar_mid", c)
	barMid.Position = wbTransformPt(wbVec3{0, sc.Y * 0.34, 0}, pos, rot, wbVec3{1, 1, 1})
	barMid.RotationEuler = rot
	barMid.Scale = wbVec3{sc.X, sc.Y * 0.14, sc.Z}

	return []wbMeshData{left, right, barTop, barMid}
}

func makePlatformMeshesWB(name string, c wbRGBA, pos, rot, sc wbVec3) []wbMeshData {
	topH := sc.Y * 0.25
	legH := sc.Y - topH
	top := makeUnitBoxWB(name+"_top", c)
	top.Position = wbTransformPt(wbVec3{0, legH, 0}, pos, rot, wbVec3{1, 1, 1})
	top.RotationEuler = rot
	top.Scale = wbVec3{sc.X, topH, sc.Z}

	out := []wbMeshData{top}
	for idx, pt := range []wbVec3{
		{-sc.X * 0.38, 0, -sc.Z * 0.38},
		{sc.X * 0.38, 0, -sc.Z * 0.38},
		{-sc.X * 0.38, 0, sc.Z * 0.38},
		{sc.X * 0.38, 0, sc.Z * 0.38},
	} {
		leg := makeUnitBoxWB(fmt.Sprintf("%s_leg_%d", name, idx), c)
		leg.Position = wbTransformPt(pt, pos, rot, wbVec3{1, 1, 1})
		leg.RotationEuler = rot
		leg.Scale = wbVec3{0.35, legH, 0.35}
		out = append(out, leg)
	}
	return out
}

func makeTunnelMeshesWB(name string, c wbRGBA, pos, rot, sc wbVec3) []wbMeshData {
	postW := sc.X * 0.18
	postH := sc.Y * 0.78
	left := makeUnitBoxWB(name+"_wall_l", c)
	left.Position = wbTransformPt(wbVec3{-sc.X * 0.41, 0, 0}, pos, rot, wbVec3{1, 1, 1})
	left.RotationEuler = rot
	left.Scale = wbVec3{postW, postH, sc.Z}

	right := makeUnitBoxWB(name+"_wall_r", c)
	right.Position = wbTransformPt(wbVec3{sc.X * 0.41, 0, 0}, pos, rot, wbVec3{1, 1, 1})
	right.RotationEuler = rot
	right.Scale = wbVec3{postW, postH, sc.Z}

	roof := makeUnitBoxWB(name+"_roof", c)
	roof.Position = wbTransformPt(wbVec3{0, postH, 0}, pos, rot, wbVec3{1, 1, 1})
	roof.RotationEuler = rot
	roof.Scale = wbVec3{sc.X, sc.Y * 0.22, sc.Z}

	return []wbMeshData{left, right, roof}
}
