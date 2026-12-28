package project

import (
	"errors"
	"fmt"
	"slices"

	"gopkg.in/yaml.v3"
)

// MaxManifestBytes is the largest project manifest DecodeManifest reads.
const MaxManifestBytes = 1 << 20

// ErrManifestTooLarge reports a manifest of more than MaxManifestBytes.
var ErrManifestTooLarge = errors.New("the file is too large")

// DecodeManifest reads a project manifest from its bytes, for a caller that has
// the file and no checkout around it, such as a server that reads a repository
// through its API. The manifest is checked as LoadWithOptions checks it, less the
// checks that read files beside it and the plugins the process has registered.
//
// It opens no file, starts no program and loads no plugin, whatever the manifest
// declares, so the manifest can come from an unknown person. The
// context files beside the content are not read, so the project resolves which
// files are content and how each is read, but no governance of a file.
func DecodeManifest(data []byte) (*KapiProject, error) {
	if len(data) > MaxManifestBytes {
		return nil, ErrManifestTooLarge
	}
	var p KapiProject
	if err := yaml.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("parse project manifest: %w", RecipeYAMLError(err))
	}
	if err := p.validate(LoadOptions{SkipRequiresCheck: true}); err != nil {
		return nil, fmt.Errorf("invalid project manifest: %w", err)
	}
	return &p, nil
}

// AtSourceLanguage returns a copy of the project whose content paths have the
// source language of each item in place of `{lang}`, as ExpandItems expands them
// on the disk. ContentItemForPath then claims, for a path that is on no disk, the
// files a run over a checkout finds.
func (p *KapiProject) AtSourceLanguage() *KapiProject {
	out := *p
	out.claims = nil
	out.Collections = slices.Clone(p.Collections)
	for i := range out.Collections {
		c := &out.Collections[i]
		c.Content = slices.Clone(c.Content)
		at := func(item ContentItem) string {
			return ResolvePathPattern(item.Path, string(item.ResolvedSourceLanguage(c, p.Defaults)))
		}
		c.Base = at(ContentItem{Path: c.Base})
		c.Path = at(ContentItem{Path: c.Path})
		for j := range c.Content {
			c.Content[j].Path = at(c.Content[j])
		}
	}
	return &out
}
