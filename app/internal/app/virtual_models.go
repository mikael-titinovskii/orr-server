package app

import (
	"fmt"

	"github.com/mikael-titinovskii/orr-server/internal/store"
)

// virtualModel is one per-key client-facing alias. Every alias resolves to a
// configured base model; its provider choice is controlled through the normal
// routing surface, just like any other model.
type virtualModel struct {
	Model string `json:"model"`
	Base  string `json:"base"`
}

func validateVirtualModel(entry virtualModel) error {
	if !validModelID(entry.Model) {
		return fmt.Errorf("model name %q must use author/model format", entry.Model)
	}
	if !validModelID(entry.Base) {
		return fmt.Errorf("base model %q must use author/model format", entry.Base)
	}
	if entry.Model == entry.Base {
		return fmt.Errorf("virtual model cannot shadow its own base model")
	}
	return nil
}

func toStoreVirtualModels(entries []virtualModel) []store.VirtualModel {
	out := make([]store.VirtualModel, len(entries))
	for i, entry := range entries {
		out[i] = store.VirtualModel{Model: entry.Model, Base: entry.Base}
	}
	return out
}

func fromStoreVirtualModels(entries []store.VirtualModel) []virtualModel {
	out := make([]virtualModel, len(entries))
	for i, entry := range entries {
		out[i] = virtualModel{Model: entry.Model, Base: entry.Base}
	}
	return out
}
