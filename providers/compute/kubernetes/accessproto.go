package kubernetes

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
)

// kubectl sends some changes (create namespace, scale) in the cluster's own
// binary form. Which fields it writes takes each kind's schema to tell, so an
// entry has the object's name, and how many copies a scale asks for. What a
// change may do is the cluster's rules' to say, whatever form it's in.

// protoPrefix begins every object in that form.
var protoPrefix = []byte("k8s\x00")

// Field numbers that every kind has in common, and a Scale's.
const (
	unknownRaw     = 2 // runtime.Unknown.raw: the object
	objectMetadata = 1
	metadataName   = 1
	scaleSpec      = 2
	scaleReplicas  = 1
)

// protoField answers field number n of a message: its bytes, or its number.
func protoField(msg []byte, n uint64) (sub []byte, number uint64, ok bool) {
	for len(msg) > 0 {
		key, size := binary.Uvarint(msg)
		if size <= 0 {
			return nil, 0, false
		}
		msg = msg[size:]
		switch key & 7 {
		case 0:
			v, size := binary.Uvarint(msg)
			if size <= 0 {
				return nil, 0, false
			}
			if msg = msg[size:]; key>>3 == n {
				return nil, v, true
			}
		case 1, 5:
			size := 8
			if key&7 == 5 {
				size = 4
			}
			if len(msg) < size {
				return nil, 0, false
			}
			msg = msg[size:]
		case 2:
			length, size := binary.Uvarint(msg)
			if size <= 0 || length > uint64(len(msg)-size) {
				return nil, 0, false
			}
			msg = msg[size:]
			if key>>3 == n {
				return msg[:length], 0, true
			}
			msg = msg[length:]
		default:
			return nil, 0, false
		}
	}
	return nil, 0, false
}

func protoChanges(raw []byte, scale bool) (changes []string, name string, err error) {
	body, found := bytes.CutPrefix(raw, protoPrefix)
	object, _, ok := protoField(body, unknownRaw)
	if !found || !ok {
		return nil, "", refuse("the change can't be read")
	}
	if meta, _, ok := protoField(object, objectMetadata); ok {
		if n, _, ok := protoField(meta, metadataName); ok {
			name = strings.ToValidUTF8(string(n[:min(len(n), 253)]), "")
		}
	}
	if scale {
		spec, _, _ := protoField(object, scaleSpec)
		_, n, _ := protoField(spec, scaleReplicas)
		return []string{fmt.Sprintf("spec.replicas=%d", n)}, name, nil
	}
	return []string{"(in the cluster's binary form: the fields aren't listed)"}, name, nil
}
