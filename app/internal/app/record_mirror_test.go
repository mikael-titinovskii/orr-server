package app

import (
	"reflect"
	"testing"

	"github.com/mikael-titinovskii/orr-server/internal/store"
)

// The persisted request record is a hand-maintained mirror of the live one:
// toStoreRecord/fromStoreRecord copy each field by name, so the two structs
// cannot be collapsed. A field added to store.RequestRecord without a
// counterpart in requestRecord is silently dropped on the way in, and the
// restart then restores a record missing it. This test fails the moment the two
// drift apart.
func TestRequestRecordMirrorsStoreRecord(t *testing.T) {
	live := reflect.TypeOf(requestRecord{})
	stored := reflect.TypeOf(store.RequestRecord{})
	for i := 0; i < stored.NumField(); i++ {
		field := stored.Field(i)
		counterpart, ok := live.FieldByName(field.Name)
		if !ok {
			t.Errorf("store.RequestRecord.%s has no requestRecord counterpart", field.Name)
			continue
		}
		if counterpart.Type != field.Type {
			t.Errorf("store.RequestRecord.%s is %s but requestRecord.%s is %s",
				field.Name, field.Type, counterpart.Name, counterpart.Type)
		}
	}
}

func TestRequestRecordRoundTripsRouteModel(t *testing.T) {
	in := requestRecord{KeyID: "k", Model: "orr/ds-alias", RouteModel: "deepseek/deepseek-chat"}
	out := fromStoreRecord(toStoreRecord(in))
	if out.RouteModel != in.RouteModel || out.Model != in.Model {
		t.Fatalf("route model round trip = %+v, want %+v", out, in)
	}
}
