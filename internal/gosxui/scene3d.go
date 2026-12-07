package gosxui

import (
	"fmt"
	"math"

	"github.com/odvcencio/orchard/internal/service"
	"m31labs.dev/gosx/engine"
	"m31labs.dev/gosx/scene"
)

// buildHeroAmbientScene recreates Orchard's calm ambient hero constellation
// (drifting graph nodes, proximity edges, fine dust particles, and soft sparks)
// using native GoSX scene primitives.
func buildHeroAmbientScene() engine.Config {
	const (
		networkNodes = 84
		width        = 10.8
		height       = 6.3
		depth        = 5.8
		edgeDistSq   = 3.4 * 3.4
		maxEdges     = 220
	)

	// Deterministic pseudo-random distribution matching the original AmbientGraph volume.
	hash01 := func(n uint32) float64 {
		x := n ^ 0x9e3779b9
		x ^= x >> 16
		x *= 0x85ebca6b
		x ^= x >> 13
		x *= 0xc2b2ae35
		x ^= x >> 16
		return float64(x&0xffffff) / float64(0x1000000)
	}

	palette := []string{"#0ea5e9", "#14b8a6", "#38bdf8", "#0284c7", "#2dd4bf"}
	nodePositions := make([]scene.Vector3, networkNodes)
	nodeColors := make([]string, networkNodes)
	nodeSizes := make([]float64, networkNodes)
	for i := 0; i < networkNodes; i++ {
		base := uint32(i*7 + 17)
		x := (hash01(base) - 0.5) * 2 * width
		y := (hash01(base+1) - 0.5) * 2 * height
		z := (hash01(base+2) - 0.5) * 2 * depth
		nodePositions[i] = scene.Vec3(x, y, z)
		nodeColors[i] = palette[i%len(palette)]
		nodeSizes[i] = 0.22 + hash01(base+3)*0.12
	}

	var edgeSegs [][2]int
	for i := 0; i < networkNodes && len(edgeSegs) < maxEdges; i++ {
		a := nodePositions[i]
		for j := i + 1; j < networkNodes && len(edgeSegs) < maxEdges; j++ {
			b := nodePositions[j]
			dx, dy, dz := a.X-b.X, a.Y-b.Y, a.Z-b.Z
			if dx*dx+dy*dy+dz*dz <= edgeDistSq {
				edgeSegs = append(edgeSegs, [2]int{i, j})
			}
		}
	}

	graphNodes := []scene.Node{
		scene.Points{
			ID:           "ambient-graph-nodes",
			Count:        networkNodes,
			Positions:    nodePositions,
			Colors:       nodeColors,
			Sizes:        nodeSizes,
			Style:        scene.PointStyleFocus,
			BlendMode:    scene.BlendAlpha,
			MinPixelSize: 2.5,
			MaxPixelSize: 6.5,
			Opacity:      0.86,
			Attenuation:  true,
		},
		scene.Mesh{
			ID:         "ambient-graph-edges",
			Geometry:   scene.LinesGeometry{Points: nodePositions, Segments: edgeSegs},
			DepthWrite: scene.Bool(false),
			Material: scene.LineBasicMaterial{
				MaterialStyle: scene.MaterialStyle{
					Color:      "#158094",
					Opacity:    scene.Float(0.24),
					BlendMode:  scene.BlendAlpha,
					RenderPass: scene.RenderAlpha,
				},
			},
		},
		scene.Points{
			ID:    "ambient-dust-field",
			Count: 360,
			Generator: &scene.PointsGenerator{
				Seed:         101,
				Stride:       4,
				OffsetX:      0,
				OffsetY:      1,
				OffsetZ:      2,
				OffsetSize:   3,
				Center:       scene.Vec3(0, 0, 0),
				Extent:       scene.Vec3(29, 17.5, 21),
				SizeMin:      0.075,
				SizeMax:      0.11,
				SizeExponent: 1.3,
			},
			Color:        "#38bdf8",
			Style:        scene.PointStyleGlow,
			BlendMode:    scene.BlendAlpha,
			MinPixelSize: 1.5,
			MaxPixelSize: 4.0,
			Opacity:      0.46,
			Attenuation:  true,
		},
		scene.Points{
			ID:    "ambient-highlight-sparks",
			Count: 65,
			Generator: &scene.PointsGenerator{
				Seed:         409,
				Stride:       4,
				OffsetX:      0,
				OffsetY:      1,
				OffsetZ:      2,
				OffsetSize:   3,
				Center:       scene.Vec3(0, 0, 0),
				Extent:       scene.Vec3(23.5, 14.5, 14),
				SizeMin:      0.20,
				SizeMax:      0.32,
				SizeExponent: 1.2,
			},
			Color:        "#38bdf8",
			Style:        scene.PointStyleGlow,
			BlendMode:    scene.BlendAlpha,
			MinPixelSize: 2.5,
			MaxPixelSize: 7.5,
			Opacity:      0.74,
			Attenuation:  true,
		},
	}

	props := scene.Props{
		Background:  "transparent",
		Responsive:  scene.Bool(true),
		FillHeight:  scene.Bool(true),
		CanvasAlpha: scene.Bool(true),
		AutoRotate:  scene.Bool(false),
		Controls:    "none",
		AriaLabel:   "Ambient structural code graph",
		Camera: scene.PerspectiveCamera{
			Position: scene.Vec3(0, 0, 22),
			FOV:      48,
		},
		Graph: scene.NewGraph(graphNodes...),
	}
	cfg := props.EngineConfig()
	cfg.MountID = "orchard-hero-ambient"
	return cfg
}

// buildCallGraphScene converts an in-process Canopy/Orchard CallGraphResult
// into an interactive GoSX Scene3D WebGPU/WebGL 3D visualization.
func buildCallGraphScene(cg *service.CallGraphResult) engine.Config {
	graphNodes := []scene.Node{
		scene.AmbientLight{Color: "#e2e8f0", Intensity: 0.78},
		scene.DirectionalLight{
			Color:     "#ffffff",
			Intensity: 1.1,
			Direction: scene.Vec3(0.35, -0.9, -0.5),
		},
		scene.DirectionalLight{
			Color:     "#22d3ee",
			Intensity: 0.5,
			Direction: scene.Vec3(-0.5, 0.6, 0.4),
		},
	}

	if cg != nil && len(cg.Definitions) > 0 {
		// Deterministic file-clustered 3D ring layout for up to 140 top entities.
		limit := min(len(cg.Definitions), 140)
		fileClusters := make(map[string]int)
		for i := 0; i < limit; i++ {
			f := cg.Definitions[i].File
			if _, ok := fileClusters[f]; !ok {
				fileClusters[f] = len(fileClusters)
			}
		}
		clusterCount := max(len(fileClusters), 1)

		posByKey := make(map[string]scene.Vector3, limit)
		posByName := make(map[string]scene.Vector3, limit)
		perClusterIdx := make(map[string]int)

		for i := 0; i < limit; i++ {
			def := cg.Definitions[i]
			cIdx := fileClusters[def.File]
			localIdx := perClusterIdx[def.File]
			perClusterIdx[def.File] = localIdx + 1

			clusterAngle := (2 * math.Pi * float64(cIdx)) / float64(clusterCount)
			clusterRadius := 1.45
			if clusterCount > 4 {
				clusterRadius = 2.3 + math.Mod(float64(cIdx)*0.6, 1.5)
			}
			localAngle := float64(localIdx) * 1.45
			localR := 0.55 + float64(localIdx%3)*0.32

			x := math.Cos(clusterAngle)*clusterRadius + math.Cos(localAngle)*localR
			z := math.Sin(clusterAngle)*clusterRadius + math.Sin(localAngle)*localR
			y := (float64(localIdx%4) - 1.5) * 0.42

			pos := scene.Vec3(x, y, z)
			key := def.File + "::" + def.Name
			posByKey[key] = pos
			if _, exists := posByName[def.Name]; !exists {
				posByName[def.Name] = pos
			}

			color := entityKindHexColor(def.Kind)
			radius := 0.24
			if limit > 30 {
				radius = 0.16
			}
			if def.Kind == "type" || def.Kind == "interface" || def.Kind == "struct" {
				radius += 0.05
			}
			graphNodes = append(graphNodes, scene.Mesh{
				ID:       fmt.Sprintf("cg-node-%d", i),
				Geometry: scene.SphereGeometry{Radius: radius, Segments: 18},
				Material: scene.StandardMaterial{
					Color:     color,
					Roughness: 0.3,
					Metalness: 0.28,
				},
				Position: pos,
			})
		}

		var edgePts scene.LinePoints
		var edgeSegs [][2]int
		edgeLimit := min(len(cg.Edges), 320)
		for i := 0; i < edgeLimit; i++ {
			e := cg.Edges[i]
			from, ok1 := posByKey[e.CallerFile+"::"+e.CallerName]
			if !ok1 {
				from, ok1 = posByName[e.CallerName]
			}
			to, ok2 := posByKey[e.CalleeFile+"::"+e.CalleeName]
			if !ok2 {
				to, ok2 = posByName[e.CalleeName]
			}
			if ok1 && ok2 {
				baseIdx := len(edgePts)
				edgePts = append(edgePts, from, to)
				edgeSegs = append(edgeSegs, [2]int{baseIdx, baseIdx + 1})
			}
		}
		if len(edgeSegs) > 0 {
			graphNodes = append(graphNodes, scene.Mesh{
				ID:         "cg-edges",
				Geometry:   scene.LinesGeometry{Points: edgePts, Segments: edgeSegs},
				DepthWrite: scene.Bool(false),
				Material: scene.LineBasicMaterial{
					MaterialStyle: scene.MaterialStyle{
						Color:      "#38bdf8",
						Opacity:    scene.Float(0.45),
						BlendMode:  scene.BlendAlpha,
						RenderPass: scene.RenderAlpha,
					},
				},
			})
		}
	}

	props := scene.Props{
		Background:           "transparent",
		Responsive:           scene.Bool(true),
		FillHeight:           scene.Bool(true),
		CanvasAlpha:          scene.Bool(true),
		AutoRotate:           scene.Bool(true),
		Controls:             "orbit",
		PickSignalNamespace:  "callgraph",
		SelectionInputSignal: "callgraph.selectedID",
		AriaLabel:            "Interactive 3D repository call graph",
		Camera: scene.PerspectiveCamera{
			Position: scene.Vec3(0, 0.7, 5.4),
			FOV:      48,
		},
		Graph: scene.NewGraph(graphNodes...),
	}
	cfg := props.EngineConfig()
	cfg.MountID = "orchard-callgraph-scene3d"
	return cfg
}

func entityKindHexColor(kind string) string {
	switch kind {
	case "function", "func":
		return "#14b8a6"
	case "method":
		return "#3b82f6"
	case "type", "struct", "class":
		return "#0ea5e9"
	case "interface", "trait":
		return "#f59e0b"
	default:
		return "#64748b"
	}
}
