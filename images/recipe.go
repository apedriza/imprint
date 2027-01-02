/*
Copyright 2026 The Imprint Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package images embeds the node image recipe, so the controller can tell which recipe a build uses.
package images

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"slices"
)

//go:embed all:builder all:distribution all:platform all:system
var recipe embed.FS

// RecipeHash identifies the content of the recipe. builder/build.sh computes the same value from the
// copy in the builder image and refuses to build when they differ.
func RecipeHash() (string, error) {
	var paths []string
	err := fs.WalkDir(recipe, ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			paths = append(paths, path)
		}
		return err
	})
	if err != nil {
		return "", err
	}
	slices.Sort(paths)

	total := sha256.New()
	for _, path := range paths {
		content, err := recipe.ReadFile(path)
		if err != nil {
			return "", err
		}
		// Same format as sha256sum.
		_, _ = fmt.Fprintf(total, "%x  ./%s\n", sha256.Sum256(content), path)
	}
	return hex.EncodeToString(total.Sum(nil)), nil
}
