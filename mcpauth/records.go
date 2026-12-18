package mcpauth

import (
	"errors"
	"time"
)

// Server is the discovered metadata of one remote server and its auth
// server.
type Server struct {
	Resource    string   `json:"resource"` // canonical server URL (RFC 8707)
	Issuer      string   `json:"issuer"`
	AuthURL     string   `json:"authorization_endpoint"`
	TokenURL    string   `json:"token_endpoint"`
	RegisterURL string   `json:"registration_endpoint,omitempty"`
	RevokeURL   string   `json:"revocation_endpoint,omitempty"`
	Scopes      []string `json:"scopes,omitempty"` // scopes the server asks for
	CIMD        bool     `json:"cimd,omitempty"`
	IssParam    bool     `json:"iss_param,omitempty"`
	AuthMethods []string `json:"auth_methods,omitempty"` // token endpoint auth methods
}

// Registration is the client of one application at one auth server.
type Registration struct {
	Kind         string    `json:"kind"`
	ID           string    `json:"client_id"`
	Secret       string    `json:"client_secret,omitempty"`
	Issuer       string    `json:"issuer"`
	RedirectURIs []string  `json:"redirect_uris,omitempty"` // registered return addresses (DCR)
	SecretExpiry time.Time `json:"secret_expires_at,omitzero"`
}

// Token is one grant. An empty RefreshToken cannot renew.
type Token struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	TokenType    string    `json:"token_type,omitempty"`
	Expiry       time.Time `json:"expiry,omitzero"`
	Scopes       []string  `json:"scopes,omitempty"`
	ObtainedAt   time.Time `json:"obtained_at"`
}

// Ended records why a login stopped.
type Ended struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason"`
}

// Record is the OAuth state of one login. A logout keeps Server and Client
// and drops Token, so the next login needs no new registration. Tool is the
// entry or connector that made the login; it is data only and never part of
// the key.
type Record struct {
	Tool   string        `json:"tool,omitempty"`
	Server *Server       `json:"server,omitempty"`
	Client *Registration `json:"client,omitempty"`
	Token  *Token        `json:"token,omitempty"`
	Ended  *Ended        `json:"ended,omitempty"`
}

// Registration kinds: how the client at the auth server was obtained.
const (
	RegCIMD   = "cimd"    // a client ID metadata document URL is the client id
	RegDCR    = "dcr"     // dynamic client registration (RFC 7591)
	RegOwnApp = "own_app" // the user's own app: client id and secret
	RegAuto   = "auto"    // pick in the order own app, CIMD, DCR
)

// ErrNoRecord is a login with no stored OAuth record.
var ErrNoRecord = errors.New("no OAuth record")
