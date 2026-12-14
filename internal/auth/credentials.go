// Package auth signs the user in to the platform and keeps a valid access token.
package auth

import (
	"time"

	"golang.org/x/oauth2"

	"github.com/cml-x/rmia-cli/internal/config"
)

// Credentials are what login leaves behind: the platform and the user's tokens.
type Credentials struct {
	Profile      config.Profile `json:"profile"`
	AccessToken  string         `json:"accessToken"`
	RefreshToken string         `json:"refreshToken,omitempty"`
	IDToken      string         `json:"idToken,omitempty"`
	TokenType    string         `json:"tokenType,omitempty"`
	Expiry       time.Time      `json:"expiry"`
	// Claims are those of the user when they do not come from an ID token: the hosted MCP
	// server reads them from the sign-in service with the access token of the caller.
	Claims map[string]any `json:"-"`
}

// UserClaims are the claims of the user, for display only.
func (c Credentials) UserClaims() map[string]any {
	if c.Claims != nil {
		return c.Claims
	}
	claims, _ := Claims(c.IDToken)
	return claims
}

func (c Credentials) token() *oauth2.Token {
	return &oauth2.Token{AccessToken: c.AccessToken, RefreshToken: c.RefreshToken, TokenType: c.TokenType, Expiry: c.Expiry}
}

func credentialsFrom(profile config.Profile, previous Credentials, t *oauth2.Token) Credentials {
	c := Credentials{
		Profile:      profile,
		AccessToken:  t.AccessToken,
		RefreshToken: config.FirstOf(t.RefreshToken, previous.RefreshToken),
		IDToken:      previous.IDToken,
		TokenType:    t.TokenType,
		Expiry:       t.Expiry,
	}
	if id, ok := t.Extra("id_token").(string); ok && id != "" {
		c.IDToken = id
	}
	return c
}
