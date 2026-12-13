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
