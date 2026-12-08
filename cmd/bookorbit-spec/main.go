package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/jsonv"
	"github.com/aaronkyriesenbach/bookorbit-reconciler/internal/kinds"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	url := flag.String("url", "http://localhost:13000", "BookOrbit base URL started with SWAGGER_ENABLED=true")
	out := flag.String("out", "openapi/bookorbit.json", "file to write")
	flag.Parse()

	hc := &http.Client{Timeout: 30 * time.Second}
	resp, err := hc.Get(strings.TrimRight(*url, "/") + "/api/docs-json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET /api/docs-json returned HTTP %d (is SWAGGER_ENABLED=true?)", resp.StatusCode)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	spec, err := jsonv.Parse(data)
	if err != nil {
		return err
	}
	root, ok := spec.(jsonv.Object)
	if !ok {
		return fmt.Errorf("unexpected spec shape")
	}
	paths, ok := root["paths"].(jsonv.Object)
	if !ok {
		return fmt.Errorf("spec has no paths")
	}

	wanted := map[string]map[string]bool{}
	for _, op := range kinds.Operations() {
		key := kinds.NormalizePath("/api/v1" + op.Path)
		if wanted[key] == nil {
			wanted[key] = map[string]bool{}
		}
		wanted[key][strings.ToLower(op.Method)] = true
	}

	kept := jsonv.Object{}
	for path, item := range paths {
		methods := wanted[kinds.NormalizePath(path)]
		if methods == nil {
			continue
		}
		itemObj, ok := item.(jsonv.Object)
		if !ok {
			continue
		}
		filtered := jsonv.Object{}
		for method, op := range itemObj {
			if methods[method] {
				filtered[method] = slim(op)
			}
		}
		if len(filtered) > 0 {
			kept[path] = filtered
		}
	}
	result := jsonv.Object{
		"openapi": root["openapi"],
		"info":    root["info"],
		"paths":   kept,
	}
	if err := os.WriteFile(*out, append(jsonv.MarshalIndent(result), '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s: %d of %d paths kept (server %s)\n", *out, len(kept), len(paths), versionOf(root))
	return nil
}

func slim(op jsonv.Value) jsonv.Value {
	obj, ok := op.(jsonv.Object)
	if !ok {
		return op
	}
	out := jsonv.Object{}
	for _, k := range []string{"operationId", "tags", "x-api-key", "x-public", "x-api-key-read-safe"} {
		if v, present := obj[k]; present {
			out[k] = v
		}
	}
	return out
}

func versionOf(root jsonv.Object) string {
	if info, ok := root["info"].(jsonv.Object); ok {
		if v, ok := info["version"].(jsonv.String); ok {
			return string(v)
		}
	}
	return "unknown"
}
