// Package core embeds a single Mihomo instance in an authorized mobile VPN
// service. It does not create a system tunnel, change routes or persist YAML.
package core

import "time"

const (
	Version = "v1.19.36"
	MTU     = 1400
	MaxYAML = 2 << 20
)

type Request struct {
	Op          string `json:"op"`
	YAML        string `json:"yaml"`
	Revision    string `json:"revision"`
	Base        string `json:"base"`
	Home        string `json:"home"`
	Mode        string `json:"mode"`
	FD          int    `json:"fd"`
	Group       string `json:"group"`
	Node        string `json:"node"`
	SelectionID string `json:"selectionID,omitempty"`
}

type Response struct {
	OK             bool         `json:"ok"`
	Error          string       `json:"error,omitempty"`
	Running        bool         `json:"running"`
	Version        string       `json:"version"`
	Revision       string       `json:"revision"`
	SelectionID    string       `json:"selectionID,omitempty"`
	Mode           string       `json:"mode,omitempty"`
	MixedPort      int          `json:"mixedPort"`
	Groups         []Group      `json:"groups"`
	Rules          []Rule       `json:"rules"`
	Connections    []Connection `json:"connections"`
	UploadTotal    int64        `json:"uploadTotal"`
	DownloadTotal  int64        `json:"downloadTotal"`
	UploadRate     int64        `json:"uploadRate"`
	DownloadRate   int64        `json:"downloadRate"`
	BlockedSockets uint64       `json:"blockedSockets"`
	Truncated      bool         `json:"truncated,omitempty"`
}

type Group struct {
	Name string   `json:"name"`
	Type string   `json:"type"`
	Line int      `json:"line"`
	Now  string   `json:"now"`
	All  []string `json:"all"`
}

type Rule struct {
	Line int    `json:"line"`
	Text string `json:"text"`
	Hits uint64 `json:"hits"`
}

// Connection is deliberately narrower than Mihomo's TrackerInfo. Leave out
// authentication identities, local paths, server configuration and raw logs.
type Connection struct {
	ID              string    `json:"id"`
	Start           time.Time `json:"start"`
	Revision        string    `json:"revision"`
	Host            string    `json:"host"`
	DestinationIP   string    `json:"destinationIP"`
	DestinationPort uint16    `json:"destinationPort"`
	Network         string    `json:"network"`
	Type            string    `json:"type"`
	Rule            string    `json:"rule"`
	RulePayload     string    `json:"rulePayload"`
	Chains          []string  `json:"chains"`
	Upload          int64     `json:"upload"`
	Download        int64     `json:"download"`
}

func emptyResponse() Response {
	return Response{OK: true, Version: Version, Groups: []Group{}, Rules: []Rule{}, Connections: []Connection{}}
}
