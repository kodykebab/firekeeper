package model

import "strings"

// imageHost marks the images that Firekeeper built. Each node reaches them at its own loopback address.
const imageHost = "firekeeper.internal/"

// ImageRegistry says which node keeps the images that Firekeeper built.
type ImageRegistry struct {
	// NodeKey is empty when no node keeps images.
	NodeKey   []byte   `json:"node_key,omitempty"`
	Addresses []string `json:"addresses,omitempty"`
	// AllowedNodeKeys is only set on the node that keeps the images.
	AllowedNodeKeys [][]byte `json:"allowed_node_keys,omitempty"`
}

// BuiltImage returns the name of an image that Firekeeper built for a workload.
func BuiltImage(workloadID, digest string) string { return imageHost + workloadID + "@" + digest }

// BuiltImagePath returns the part of the name after the host, when Firekeeper built the image.
func BuiltImagePath(image string) (path string, built bool) {
	return strings.CutPrefix(image, imageHost)
}

// ImageDigest returns the digest in an image name, or "".
func ImageDigest(image string) string {
	_, digest, _ := strings.Cut(image, "@")
	return digest
}
