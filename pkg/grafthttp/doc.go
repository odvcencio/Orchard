// Package grafthttp implements the Graft structural VCS HTTP protocol.
//
// Object Model:
//   - TypeBlob: file content
//   - TypeTree: directory structure (entries with blob/subtree/entitylist hashes)
//   - TypeCommit: commit with tree hash, parents, metadata
//   - TypeTag: annotated tag pointing to any object
//   - TypeEntity: single structural code entity (function, type, method)
//   - TypeEntityList: collection of entity references for a file
//
// The key distinction from Git: TypeEntity and TypeEntityList are first-class
// objects, enabling structural diffs, entity-level blame, and semantic merge.
package grafthttp
