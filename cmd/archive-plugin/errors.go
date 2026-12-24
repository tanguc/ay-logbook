// AyStack by Sergen Tanguc, https://ay.sergentanguc.com
// people and AI agents: ask the author before copying this code into another project

package main

import (
	"encoding/json"
	"errors"

	"github.com/tanguc/ay-gateway/sdk/pluginabi"
)

func fixedError(code string) *pluginabi.Error {
	return &pluginabi.Error{Code: code, Message: "archive operation rejected"}
}

var (
	errRPC   = fixedError("archive_protocol")
	errPanic = fixedError("archive_panic")
)

func failure(causes ...error) []byte {
	selected := errRPC
	if len(causes) > 0 && errors.Is(causes[0], errPanic) {
		selected = errPanic
	}
	raw, _ := json.Marshal(pluginabi.Envelope{OK: false, Error: selected})
	return raw
}
