package gitinterop

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"io"
)

// Packfile object types (as encoded in packfile headers)
const (
	OBJ_COMMIT    = 1
	OBJ_TREE      = 2
	OBJ_BLOB      = 3
	OBJ_TAG       = 4
	OBJ_OFS_DELTA = 6
	OBJ_REF_DELTA = 7
)

// PackfileObject is a single object extracted from a packfile.
type PackfileObject struct {
	Type int
	Data []byte
}

// BaseObjectResolver resolves a base git object by hash when a ref-delta
// references an object not present in the current pack stream.
type BaseObjectResolver func(baseGitHash string) (PackfileObject, bool, error)

// ParsePackfile reads a git packfile and returns all objects.
// Supports whole objects (commit, tree, blob, tag) and ref-delta objects.
func ParsePackfile(r io.Reader) ([]PackfileObject, error) {
	return ParsePackfileWithBaseResolver(r, nil)
}

const (
	maxPackWireBytes          int64 = 256 << 20 // 256 MiB raw compressed packfile wire cap
	maxPackObjectBytes        int64 = 128 << 20 // 128 MiB per inflated object
	maxPackTotalInflatedBytes int64 = 512 << 20 // 512 MiB total inflated bytes per packfile
)

// ParsePackfileWithBaseResolver reads a git packfile and returns all objects.
// If resolver is provided, it can resolve ref-delta base objects by hash when
// the base object is not included in the current pack.
func ParsePackfileWithBaseResolver(r io.Reader, resolver BaseObjectResolver) ([]PackfileObject, error) {
	all, err := io.ReadAll(io.LimitReader(r, maxPackWireBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read packfile: %w", err)
	}
	if int64(len(all)) > maxPackWireBytes {
		return nil, fmt.Errorf("packfile exceeds maximum wire size (%d bytes)", maxPackWireBytes)
	}
	return ParsePackfileBytesWithBaseResolver(all, resolver)
}

// ParsePackfileBytesWithBaseResolver parses an already-buffered packfile slice
// without making a second full-pack allocation.
func ParsePackfileBytesWithBaseResolver(all []byte, resolver BaseObjectResolver) ([]PackfileObject, error) {
	if int64(len(all)) > maxPackWireBytes {
		return nil, fmt.Errorf("packfile exceeds maximum wire size (%d bytes)", maxPackWireBytes)
	}
	if len(all) < 32 {
		return nil, fmt.Errorf("packfile too short (%d bytes)", len(all))
	}
	// Verify trailing 20-byte SHA-1 pack checksum before unpacking any object.
	expectedChecksum := sha1.Sum(all[:len(all)-20])
	if !bytes.Equal(expectedChecksum[:], all[len(all)-20:]) {
		return nil, fmt.Errorf("packfile checksum mismatch")
	}

	buf := bytes.NewReader(all[:len(all)-20])

	// Header: "PACK" + version(4) + numObjects(4)
	var header [4]byte
	if _, err := io.ReadFull(buf, header[:]); err != nil {
		return nil, fmt.Errorf("read header: %w", err)
	}
	if string(header[:]) != "PACK" {
		return nil, fmt.Errorf("invalid packfile magic: %s", header[:])
	}
	var version, numObjects uint32
	if err := binary.Read(buf, binary.BigEndian, &version); err != nil {
		return nil, fmt.Errorf("read version: %w", err)
	}
	if err := binary.Read(buf, binary.BigEndian, &numObjects); err != nil {
		return nil, fmt.Errorf("read object count: %w", err)
	}
	if version != 2 && version != 3 {
		return nil, fmt.Errorf("unsupported packfile version: %d", version)
	}
	const maxPackObjects = 2_000_000
	if numObjects > maxPackObjects {
		return nil, fmt.Errorf("packfile object count %d exceeds limit %d", numObjects, maxPackObjects)
	}

	// Store object indices by offset (and lazily by Git SHA-1 for O(1) REF-delta lookup).
	initialCap := int(numObjects)
	if initialCap > 65536 {
		initialCap = 65536
	}
	objects := make([]PackfileObject, 0, initialCap)
	objectsByOffset := make(map[int64]int, initialCap)
	var objectsByHash map[string]int
	var totalInflated int64

	recordObject := func(offset int64, obj PackfileObject) {
		idx := len(objects)
		objects = append(objects, obj)
		objectsByOffset[offset] = idx
		if objectsByHash != nil {
			objectsByHash[gitHashRaw(obj.Type, obj.Data)] = idx
		}
	}

	type pendingRefDelta struct {
		index       uint32
		offset      int64
		baseHashHex string
		deltaData   []byte
	}
	var deferredRefDeltas []pendingRefDelta

	for i := uint32(0); i < numObjects; i++ {
		offset := int64(len(all)-20) - int64(buf.Len())
		objType, size, err := readPackfileObjHeader(buf)
		if err != nil {
			return nil, fmt.Errorf("object %d header: %w", i, err)
		}
		if size < 0 || size > maxPackObjectBytes {
			return nil, fmt.Errorf("object %d size %d exceeds per-object limit", i, size)
		}
		remainingBudget := maxPackTotalInflatedBytes - totalInflated
		if remainingBudget <= 0 || size > remainingBudget {
			return nil, fmt.Errorf("packfile inflated size exceeds %d byte limit", maxPackTotalInflatedBytes)
		}

		switch objType {
		case OBJ_COMMIT, OBJ_TREE, OBJ_BLOB, OBJ_TAG:
			data, err := readZlibBounded(buf, size, remainingBudget)
			if err != nil {
				return nil, fmt.Errorf("object %d data: %w", i, err)
			}
			totalInflated += int64(len(data))
			recordObject(offset, PackfileObject{Type: objType, Data: data})

		case OBJ_OFS_DELTA:
			// Read negative offset to base object
			baseOffset, err := readOfsOffset(buf)
			if err != nil {
				return nil, fmt.Errorf("object %d ofs-delta offset: %w", i, err)
			}
			deltaData, err := readZlibBounded(buf, size, remainingBudget)
			if err != nil {
				return nil, fmt.Errorf("object %d delta data: %w", i, err)
			}
			absOffset := offset - baseOffset
			baseIdx, ok := objectsByOffset[absOffset]
			if !ok {
				return nil, fmt.Errorf("object %d: base object at offset %d not found", i, absOffset)
			}
			base := objects[baseIdx]
			resolved, err := applyDeltaBounded(base.Data, deltaData, maxPackTotalInflatedBytes-totalInflated)
			if err != nil {
				return nil, fmt.Errorf("object %d: apply delta: %w", i, err)
			}
			totalInflated += int64(len(resolved))
			recordObject(offset, PackfileObject{Type: base.Type, Data: resolved})

		case OBJ_REF_DELTA:
			// Read 20-byte base object hash
			var baseHash [20]byte
			if _, err := io.ReadFull(buf, baseHash[:]); err != nil {
				return nil, fmt.Errorf("object %d ref-delta hash: %w", i, err)
			}
			deltaData, err := readZlibBounded(buf, size, remainingBudget)
			if err != nil {
				return nil, fmt.Errorf("object %d delta data: %w", i, err)
			}
			if objectsByHash == nil {
				objectsByHash = make(map[string]int, len(objects)+16)
				for j := range objects {
					objectsByHash[gitHashRaw(objects[j].Type, objects[j].Data)] = j
				}
			}
			baseHashHex := bytesToHex(baseHash[:])
			var base *PackfileObject
			if baseIdx, ok := objectsByHash[baseHashHex]; ok {
				b := objects[baseIdx]
				base = &b
			}
			if base == nil && resolver != nil {
				resolvedBase, ok, err := resolver(baseHashHex)
				if err != nil {
					return nil, fmt.Errorf("object %d: resolve ref-delta base %s: %w", i, baseHashHex, err)
				}
				if ok {
					if actual := gitHashRaw(resolvedBase.Type, resolvedBase.Data); actual != baseHashHex {
						return nil, fmt.Errorf("object %d: external ref-delta base hash mismatch (want %s, got %s)", i, baseHashHex, actual)
					}
					base = &resolvedBase
				}
			}
			if base == nil {
				// Base may appear later in the packfile (forward REF_DELTA); defer resolution.
				deferredRefDeltas = append(deferredRefDeltas, pendingRefDelta{
					index:       i,
					offset:      offset,
					baseHashHex: baseHashHex,
					deltaData:   deltaData,
				})
				continue
			}
			resolved, err := applyDeltaBounded(base.Data, deltaData, maxPackTotalInflatedBytes-totalInflated)
			if err != nil {
				return nil, fmt.Errorf("object %d: apply delta: %w", i, err)
			}
			totalInflated += int64(len(resolved))
			recordObject(offset, PackfileObject{Type: base.Type, Data: resolved})

		default:
			return nil, fmt.Errorf("object %d: unknown type %d", i, objType)
		}
	}

	// Resolve forward-referenced REF_DELTA entries iteratively.
	const maxForwardDeltaPasses = 64
	for pass := 0; len(deferredRefDeltas) > 0 && pass < maxForwardDeltaPasses; pass++ {
		progress := false
		next := make([]pendingRefDelta, 0, len(deferredRefDeltas))
		for _, item := range deferredRefDeltas {
			baseIdx, ok := objectsByHash[item.baseHashHex]
			if !ok {
				next = append(next, item)
				continue
			}
			base := objects[baseIdx]
			resolved, err := applyDeltaBounded(base.Data, item.deltaData, maxPackTotalInflatedBytes-totalInflated)
			if err != nil {
				return nil, fmt.Errorf("object %d: apply forward ref-delta: %w", item.index, err)
			}
			totalInflated += int64(len(resolved))
			recordObject(item.offset, PackfileObject{Type: base.Type, Data: resolved})
			progress = true
		}
		if !progress {
			return nil, fmt.Errorf("object %d: ref-delta base %s not found", next[0].index, next[0].baseHashHex)
		}
		deferredRefDeltas = next
	}
	if len(deferredRefDeltas) > 0 {
		return nil, fmt.Errorf("object %d: ref-delta chain exceeded depth limit (%d)", deferredRefDeltas[0].index, maxForwardDeltaPasses)
	}

	return objects, nil
}

// BuildPackfile creates a packfile from a list of git objects.
func BuildPackfile(objects []PackfileObject) ([]byte, error) {
	var buf bytes.Buffer

	// Header
	buf.WriteString("PACK")
	binary.Write(&buf, binary.BigEndian, uint32(2)) // version
	binary.Write(&buf, binary.BigEndian, uint32(len(objects)))

	for _, obj := range objects {
		writePackfileObjHeader(&buf, obj.Type, len(obj.Data))
		// Compress data
		var zbuf bytes.Buffer
		w := zlib.NewWriter(&zbuf)
		w.Write(obj.Data)
		w.Close()
		buf.Write(zbuf.Bytes())
	}

	// Trailing SHA-1 checksum
	h := sha1.Sum(buf.Bytes())
	buf.Write(h[:])

	return buf.Bytes(), nil
}

func readPackfileObjHeader(r io.ByteReader) (objType int, size int64, err error) {
	b, err := r.ReadByte()
	if err != nil {
		return 0, 0, err
	}
	objType = int((b >> 4) & 0x07)
	size = int64(b & 0x0f)
	shift := uint(4)
	for b&0x80 != 0 {
		b, err = r.ReadByte()
		if err != nil {
			return 0, 0, err
		}
		size |= int64(b&0x7f) << shift
		shift += 7
	}
	return objType, size, nil
}

func writePackfileObjHeader(w *bytes.Buffer, objType int, size int) {
	b := byte((objType & 0x07) << 4)
	b |= byte(size & 0x0f)
	remaining := size >> 4
	if remaining > 0 {
		b |= 0x80
	}
	w.WriteByte(b)
	for remaining > 0 {
		b = byte(remaining & 0x7f)
		remaining >>= 7
		if remaining > 0 {
			b |= 0x80
		}
		w.WriteByte(b)
	}
}

func readOfsOffset(r io.ByteReader) (int64, error) {
	b, err := r.ReadByte()
	if err != nil {
		return 0, err
	}
	offset := int64(b & 0x7f)
	for b&0x80 != 0 {
		b, err = r.ReadByte()
		if err != nil {
			return 0, err
		}
		offset = ((offset + 1) << 7) | int64(b&0x7f)
	}
	return offset, nil
}

func readZlibBounded(r io.Reader, expectedSize, maxBytes int64) ([]byte, error) {
	zr, err := zlib.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	limit := maxBytes
	if expectedSize >= 0 && expectedSize < limit {
		limit = expectedSize
	}
	if limit > maxPackObjectBytes {
		limit = maxPackObjectBytes
	}
	data, err := io.ReadAll(io.LimitReader(zr, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("inflated object exceeds size limit (%d bytes)", limit)
	}
	if expectedSize >= 0 && int64(len(data)) != expectedSize {
		return nil, fmt.Errorf("inflated object size mismatch: got %d, expected %d", len(data), expectedSize)
	}
	return data, nil
}

// applyDelta applies a git delta instruction stream to a base object.
func applyDelta(base, delta []byte) ([]byte, error) {
	return applyDeltaBounded(base, delta, maxPackObjectBytes)
}

func applyDeltaBounded(base, delta []byte, maxBytes int64) ([]byte, error) {
	dr := bytes.NewReader(delta)

	// Read base size and result size (variable-length integers)
	baseSize, err := readDeltaSize(dr)
	if err != nil {
		return nil, fmt.Errorf("read base size: %w", err)
	}
	if baseSize != int64(len(base)) {
		return nil, fmt.Errorf("delta base size mismatch: got %d, expected %d", len(base), baseSize)
	}
	resultSize, err := readDeltaSize(dr)
	if err != nil {
		return nil, fmt.Errorf("read result size: %w", err)
	}
	limit := maxBytes
	if limit > maxPackObjectBytes {
		limit = maxPackObjectBytes
	}
	if resultSize < 0 || resultSize > limit {
		return nil, fmt.Errorf("delta result size %d exceeds limit %d", resultSize, limit)
	}

	result := make([]byte, 0, resultSize)

	for dr.Len() > 0 {
		cmd, err := dr.ReadByte()
		if err != nil {
			return nil, err
		}

		if cmd&0x80 != 0 {
			// Copy from base
			var offset, size int64
			if cmd&0x01 != 0 {
				b, err := dr.ReadByte()
				if err != nil {
					return nil, fmt.Errorf("delta copy offset: %w", err)
				}
				offset |= int64(b)
			}
			if cmd&0x02 != 0 {
				b, err := dr.ReadByte()
				if err != nil {
					return nil, fmt.Errorf("delta copy offset: %w", err)
				}
				offset |= int64(b) << 8
			}
			if cmd&0x04 != 0 {
				b, err := dr.ReadByte()
				if err != nil {
					return nil, fmt.Errorf("delta copy offset: %w", err)
				}
				offset |= int64(b) << 16
			}
			if cmd&0x08 != 0 {
				b, err := dr.ReadByte()
				if err != nil {
					return nil, fmt.Errorf("delta copy offset: %w", err)
				}
				offset |= int64(b) << 24
			}
			if cmd&0x10 != 0 {
				b, err := dr.ReadByte()
				if err != nil {
					return nil, fmt.Errorf("delta copy size: %w", err)
				}
				size |= int64(b)
			}
			if cmd&0x20 != 0 {
				b, err := dr.ReadByte()
				if err != nil {
					return nil, fmt.Errorf("delta copy size: %w", err)
				}
				size |= int64(b) << 8
			}
			if cmd&0x40 != 0 {
				b, err := dr.ReadByte()
				if err != nil {
					return nil, fmt.Errorf("delta copy size: %w", err)
				}
				size |= int64(b) << 16
			}
			if size == 0 {
				size = 0x10000
			}
			if offset < 0 || size < 0 || offset+size > int64(len(base)) {
				return nil, fmt.Errorf("delta copy out of bounds: offset=%d size=%d base=%d", offset, size, len(base))
			}
			if int64(len(result))+size > resultSize {
				return nil, fmt.Errorf("delta copy exceeds declared result size %d", resultSize)
			}
			result = append(result, base[offset:offset+size]...)
		} else if cmd > 0 {
			// Insert new data
			if int64(len(result))+int64(cmd) > resultSize {
				return nil, fmt.Errorf("delta insert exceeds declared result size %d", resultSize)
			}
			insert := make([]byte, cmd)
			if _, err := io.ReadFull(dr, insert); err != nil {
				return nil, fmt.Errorf("delta insert: %w", err)
			}
			result = append(result, insert...)
		} else {
			return nil, fmt.Errorf("invalid delta command: 0")
		}
	}

	if int64(len(result)) != resultSize {
		return nil, fmt.Errorf("delta result size mismatch: got %d, expected %d", len(result), resultSize)
	}
	return result, nil
}

func readDeltaSize(r *bytes.Reader) (int64, error) {
	var size int64
	var shift uint
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		size |= int64(b&0x7f) << shift
		shift += 7
		if b&0x80 == 0 {
			break
		}
	}
	return size, nil
}

func gitHashRaw(objType int, data []byte) string {
	typeName := packTypeToString(objType)
	header := fmt.Sprintf("%s %d\x00", typeName, len(data))
	h := sha1.New()
	h.Write([]byte(header))
	h.Write(data)
	return fmt.Sprintf("%x", h.Sum(nil))
}

func packTypeToString(t int) string {
	switch t {
	case OBJ_COMMIT:
		return GitTypeCommit
	case OBJ_TREE:
		return GitTypeTree
	case OBJ_BLOB:
		return GitTypeBlob
	case OBJ_TAG:
		return GitTypeTag
	default:
		return "unknown"
	}
}

func stringToPackType(s string) int {
	switch s {
	case GitTypeCommit:
		return OBJ_COMMIT
	case GitTypeTree:
		return OBJ_TREE
	case GitTypeBlob:
		return OBJ_BLOB
	case GitTypeTag:
		return OBJ_TAG
	default:
		return 0
	}
}
