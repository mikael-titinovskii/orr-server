package app

import (
	"encoding/json"
	"net/http"
)

func virtualModelsList(models []virtualModel) []virtualModel {
	if models == nil {
		return []virtualModel{}
	}
	return models
}

// serveVirtualModels reads or edits one key's virtual model aliases. PUT adds
// or updates one alias; DELETE removes the alias named by ?model=. A write that
// cannot be persisted is rolled back so memory never shows an alias the
// database did not store.
func (a *managementAPI) serveVirtualModels(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.getVirtualModels(w, r)
	case http.MethodPut:
		a.putVirtualModel(w, r)
	case http.MethodDelete:
		a.deleteVirtualModel(w, r)
	}
}

func (a *managementAPI) getVirtualModels(w http.ResponseWriter, r *http.Request) {
	keyID, ok := a.requestedKey(r)
	if !ok {
		writeError(w, 404, "unknown key")
		return
	}
	apiJSON(w, 200, map[string]any{"models": virtualModelsList(a.p.keyStats(keyID).virtualModelsSnapshot())})
}

func (a *managementAPI) virtualModelWriteKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	keyID, ok := a.requestedKey(r)
	if !ok {
		writeError(w, 404, "unknown key")
		return "", false
	}
	if keyID == "" {
		writeError(w, 400, "a key parameter is required")
		return "", false
	}
	return keyID, true
}

func (a *managementAPI) virtualModelValidationError(entry virtualModel) string {
	if err := validateVirtualModel(entry); err != nil {
		return err.Error()
	}
	if _, real := a.p.routing.modelConfig(entry.Model); real {
		return "a virtual model cannot shadow a configured model"
	}
	if _, configured := a.p.routing.modelConfig(entry.Base); !configured {
		return "unknown base model"
	}
	return ""
}

func (a *managementAPI) saveVirtualModels(w http.ResponseWriter, st *stats, rollback func(), list []virtualModel) bool {
	if db := a.p.cfg.db; db != nil {
		if err := st.saveWithRollback(db, rollback); err != nil {
			writeError(w, 500, "could not persist virtual models")
			return false
		}
	}
	apiJSON(w, 200, map[string]any{"models": virtualModelsList(list)})
	return true
}

func (a *managementAPI) putVirtualModel(w http.ResponseWriter, r *http.Request) {
	keyID, ok := a.virtualModelWriteKey(w, r)
	if !ok {
		return
	}
	var body struct {
		Model    string `json:"model"`
		Base     string `json:"base"`
		Previous string `json:"previous"`
	}
	if status, message := decodeJSONBody(w, r, &body); status != 0 {
		writeError(w, status, message)
		return
	}
	entry := virtualModel{Model: body.Model, Base: body.Base}
	if message := a.virtualModelValidationError(entry); message != "" {
		writeError(w, 400, message)
		return
	}
	st := a.p.keyStats(keyID)
	st.virtualEditMu.Lock()
	defer st.virtualEditMu.Unlock()
	oldModel := body.Model
	if body.Previous != "" {
		oldModel = body.Previous
	}
	oldEntry, oldIndex, existed := st.virtualModelAt(oldModel)
	if body.Previous != "" && body.Previous != body.Model {
		if !existed {
			writeError(w, 400, "unknown virtual model")
			return
		}
		if _, collision := st.virtualModel(body.Model); collision {
			writeError(w, 400, "a virtual model with this name already exists")
			return
		}
	}
	list := st.updateVirtualModel(oldModel, entry)
	baseChanged := existed && oldEntry.Base != entry.Base
	renamed := body.Previous != "" && body.Previous != body.Model
	var (
		oldPin, newPin       persistedPin
		hadOldPin, hadNewPin bool
		oldFavoriteCount     int
		oldClientCount       int
	)
	switch {
	case renamed:
		oldFavoriteCount = countModelInList(st.favoritesSnapshot(), oldModel)
		oldClientCount = countModelInList(st.clientModelsSnapshot(), oldModel)
		oldPin, hadOldPin = st.pinForModel(oldModel)
		newPin, hadNewPin = st.pinForModel(entry.Model)
		st.renameAliasReferences(oldModel, entry.Model, !baseChanged)
	case baseChanged:
		oldPin, hadOldPin = st.pinForModel(entry.Model)
		st.clearPin(entry.Model)
	}
	rollback := func() {
		st.rollbackVirtualModelEdit(oldModel, entry.Model, oldEntry, oldIndex, existed, entry)
	}
	if !a.saveVirtualModels(w, st, rollback, list) {
		switch {
		case renamed:
			st.restoreRenamedReferences(oldModel, entry.Model, oldFavoriteCount, oldClientCount)
			st.restoreAliasPin(oldModel, oldPin, hadOldPin)
			st.restoreAliasPin(entry.Model, newPin, hadNewPin)
		case baseChanged:
			st.restoreAliasPin(entry.Model, oldPin, hadOldPin)
		}
		return
	}
	switch {
	case renamed:
		if baseChanged {
			a.p.routing.forgetModelForKey(keyID, oldModel)
			a.p.routing.forgetModelForKey(keyID, entry.Model)
		} else {
			a.p.routing.renameModelForKey(keyID, oldModel, entry.Model)
		}
	case baseChanged:
		a.p.routing.forgetModelForKey(keyID, entry.Model)
	}
}

func (a *managementAPI) virtualModelDeleteName(r *http.Request) string {
	model := r.URL.Query().Get("model")
	if model != "" {
		return model
	}
	var body struct {
		Model string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
		return body.Model
	}
	return ""
}

func (a *managementAPI) deleteVirtualModel(w http.ResponseWriter, r *http.Request) {
	keyID, ok := a.virtualModelWriteKey(w, r)
	if !ok {
		return
	}
	model := a.virtualModelDeleteName(r)
	if model == "" {
		writeError(w, 400, "a model parameter is required")
		return
	}
	st := a.p.keyStats(keyID)
	st.virtualEditMu.Lock()
	defer st.virtualEditMu.Unlock()
	oldEntry, oldIndex, existed := st.virtualModelAt(model)
	list := st.deleteVirtualModel(model)
	var (
		pin    persistedPin
		hadPin bool
	)
	if existed {
		pin, hadPin = st.pinForModel(model)
		st.clearPin(model)
	}
	rollback := func() {
		if existed {
			st.restoreDeletedVirtualModel(oldEntry, oldIndex)
		}
	}
	if !a.saveVirtualModels(w, st, rollback, list) {
		if existed && hadPin {
			st.setPin(model, pin.Provider, pin.PinnedAt, pin.Manual)
		}
		return
	}
	if existed {
		a.p.routing.forgetModelForKey(keyID, model)
	}
}
