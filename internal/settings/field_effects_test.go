package settings

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDefaultFieldEffectRegistryMatchesSettingsSnapshot(t *testing.T) {
	typeOfSnapshot := reflect.TypeOf(SettingsSnapshot{})
	jsonFields := make(map[string]struct{}, typeOfSnapshot.NumField())
	for i := 0; i < typeOfSnapshot.NumField(); i++ {
		name := strings.Split(typeOfSnapshot.Field(i).Tag.Get("json"), ",")[0]
		require.NotEmpty(t, name)
		jsonFields[name] = struct{}{}
	}
	registry := DefaultFieldEffectRegistry()
	require.Len(t, registry, len(jsonFields))
	for field := range jsonFields {
		require.Contains(t, registry, field)
	}
	require.Equal(t, FieldEffectDynamic, registry["proxyMode"])
	require.True(t, RequiresSpecificPlannerEffect(registry["proxyMode"]))
	require.NoError(t, ValidateChangedFields(Changed{"proxyMode": true}, registry))
}

func TestSettingsPatchMatchesSettingsSnapshotFields(t *testing.T) {
	snapshotType := reflect.TypeOf(SettingsSnapshot{})
	patchType := reflect.TypeOf(SettingsPatch{})
	require.Equal(t, snapshotType.NumField(), patchType.NumField())

	snapshotFields := make(map[string]reflect.Type, snapshotType.NumField())
	for i := 0; i < snapshotType.NumField(); i++ {
		field := snapshotType.Field(i)
		jsonName := strings.Split(field.Tag.Get("json"), ",")[0]
		require.NotEmpty(t, jsonName)
		snapshotFields[jsonName] = field.Type
	}
	for i := 0; i < patchType.NumField(); i++ {
		field := patchType.Field(i)
		jsonName := strings.Split(field.Tag.Get("json"), ",")[0]
		expectedType, exists := snapshotFields[jsonName]
		require.True(t, exists, "SettingsPatch field %q not found in SettingsSnapshot", jsonName)
		require.Equal(t, reflect.Pointer, field.Type.Kind(), "SettingsPatch field %q must be a pointer", jsonName)
		require.Equal(t, expectedType, field.Type.Elem(), "SettingsPatch field %q element type mismatch", jsonName)
	}
}

func TestValidateChangedFieldsRejectsUnknownField(t *testing.T) {
	err := ValidateChangedFields(Changed{"newSetting": true}, DefaultFieldEffectRegistry())
	require.ErrorContains(t, err, "no declared effect class")
}
