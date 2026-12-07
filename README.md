# rektor87_world_builder

Standalone 3D `.glb` + `world.toml` + `world.lua` world builder written in Go with `raylib-go` for `rektor87`. It keeps world assets client-side / inside the exported `.glb` with zero wire protocol changes, and integrates with a local `llama.cpp` server (`llama-server`) for AI-assisted map generation.

## Features

* **17 3D Brushes & `.glb` Props:** `box`, `deck`, `pillar`, `ramp`, `wall`, `prism`, `arch`, `stairs`, `cylinder`, `cone`, `pyramid`, `bridge`, `fence`, `platform`, `tunnel`, `dome`, and `prop_glb` (from `./props` or `-props`), with `NoCollide` (`[N]`), `Emissive` glTF 2.0 accent glow (`[F4]`), and `InteractLua` (`[Y]`).
* **Spawn & Portal Placement + Raycast Selection:** Set or move the `DEFAULT` spawn (`[F5]`), place or move `PORTAL` anchors (`[F6]`), move any selected brush/anchor to the 3D cursor (`[Z]`), adjust portal radius (`[,]` / `[.]`), cycle anchors and jump the camera (`[` / `]`), and pick objects in 3D via raycast (`SELECT` mode, `Middle-Click`, or `Shift+Left-Click`).
* **Presets & Structural Stamps:** Quick presets (`Ctrl+1` to `Ctrl+4`) plus row, perimeter fence, and waypoint ring stamps (`Ctrl+5` to `Ctrl+7`), with full undo/redo (`Ctrl+Z` / `Ctrl+Y`).
* **Interactive `world.toml` & `world.lua` Export:** Import and edit `[world]`, `[rules]`, `[audio]`, `[[portals]]`, and `[[props]]` (`[M]` / `[F2]`), generate starter or trigger-wired `world.lua` scripts, and export `.glb` + `environment_sha256` (`Enter` or `Ctrl+S`).
* **Local `llama.cpp` Map Agent:** Open the AI prompt bar (`[T]` / `[F3]`, presets on `F5`–`F8`) to generate brushes and anchors around the 3D cursor, focus the camera on the generated geometry, and save the updated spec/manifest.
* **CLI Sanity Check & One-Key Test Run:** Run headless directory/manifest/GLB checks with `-check`, or press `[F9]` to export and launch a local test server/client.

## Build

```sh
go vet ./rektor87_world_builder.go
go build -o rektor87_world_builder ./rektor87_world_builder.go
```

## CLI Usage

```sh
# Sanity-check an existing world directory, GLB, and world.toml
./rektor87_world_builder -check -outdir ./rektor87_world -world plaza_01

# Launch the interactive 3D world builder
./rektor87_world_builder -outdir ./rektor87_world -world plaza_01 -props ./props

# Point the AI Map Agent at a local llama.cpp server
./rektor87_world_builder \
  -outdir ./rektor87_world \
  -world plaza_01 \
  -llm http://127.0.0.1:8080/v1/chat/completions \
  -model local \
  -llm-timeout 120
```

### Flags

* `-outdir`: Output directory for exported `.glb`, `world.toml`, `world.lua`, and `<world>.spec.json` (default `.`).
* `-world`: World ID / base name (default `plaza_01`).
* `-props`: Directory containing `.glb` prop files (default `./props`).
* `-spec`: Optional path to a `.spec.json` file to load on startup.
* `-toml`: Optional path to a `world.toml` file to import on startup.
* `-sync`: Mirror the exported `.glb` to `environment.glb` inside `-outdir` when `EnvFile` uses another name.
* `-check`: Run sanity checks on the world directory/files and exit without opening a window.
* `-llm`: OpenAI-compatible local `llama.cpp` chat completions endpoint.
* `-model`: Model name sent to the LLM endpoint.
* `-llm-timeout`: Request timeout in seconds for AI map generation (default `120`).

## Controls

Press `F1` inside the builder at any time to open the in-app controls overlay:

* **Camera & Mode:** `RMB` toggles fly look; `WASD` + `Q`/`E` moves (`Shift` = fast); `Tab` (or top HUD pills) cycles `BRUSH` / `ANCHOR` / `SELECT`; `Middle-Click` or `Shift+Click` selects nearest brush or anchor.
* **Spawns & Portals:** `F5` sets/moves `DEFAULT` spawn to cursor; `F6` places or moves a `PORTAL` at cursor; `Z` moves the selected brush/anchor to cursor; `[` / `]` cycles anchors and jumps camera.
* **Brushes & Transforms:** `V` cycles all 17 brushes (`1`–`9`/`0` quick keys); `R` rotates `45°`; `[`/`]` X scale, `;`/`'` Y scale, `,`/`.` Z scale (or portal radius), `+/-` uniform scale, `\` resets scale; `IJKL`/`UO` nudges; `End` grounds to `Y=0`; `Ctrl+D` duplicates; `Del`/`X` deletes.
* **Flags & Stamps:** `N` toggles `NoCollide`; `Y` toggles `InteractLua`; `F4` toggles `Emissive` glow; `H` toggles night preview; `G` toggles grid snap; `B` cycles snap step; `C` cycles palette; `Ctrl+1`–`Ctrl+4` presets; `Ctrl+5`–`Ctrl+7` row/fence/ring stamps.
* **Menus, Save & Test:** `T`/`F3` AI Map Agent; `M`/`F2` `world.toml` editor; `Ctrl+S`/`Ctrl+L`/`Ctrl+I` save spec / load spec / import `world.toml`; `Enter` exports `.glb` + `world.toml` + `world.lua`; `F9` exports and launches local test binaries.