// Copyright Mia srl
// SPDX-License-Identifier: AGPL-3.0-only or Commercial

package cmd

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mia-platform/ibdm/internal/config"
	"github.com/mia-platform/ibdm/internal/logger"
	"github.com/mia-platform/ibdm/internal/mappings"
	"github.com/mia-platform/ibdm/internal/runconfig"
)

const (
	// allMappingsSelector selects every internal mapping of the integration.
	allMappingsSelector = "all"

	// JSON Pointers of the fields of the mappings block of the configuration document, named by
	// the errors and the warnings about the selection.
	mappingsIncludePath     = "/mappings/include"
	mappingsExcludePath     = "/mappings/exclude"
	mappingsFilesPath       = "/mappings/files"
	mappingsAllowSharedPath = "/mappings/allowSharedItemTypes"
)

var (
	errAllWithOtherMappings = errors.New("'all' cannot be combined with other mapping names")
	errExcludeAllMappings   = errors.New("'all' is not a valid value for " + mappingsExcludePath)
	errEmptyMappingName     = errors.New("empty mapping name")
	errNotSyncableMapping   = errors.New("mapping is not syncable")
)

// internalSelection holds the selection of internal mappings of the mappings block. A list that is
// not set is absent from the document, which is different from an empty one.
type internalSelection struct {
	include    []string
	exclude    []string
	includeSet bool
	excludeSet bool
}

// selectionOf returns the internal selection of the mappings block of a configuration document.
func selectionOf(block runconfig.Mappings) internalSelection {
	var selection internalSelection
	if block.Include != nil {
		selection.include, selection.includeSet = *block.Include, true
	}
	if block.Exclude != nil {
		selection.exclude, selection.excludeSet = *block.Exclude, true
	}
	return selection
}

// selectedMappings is the outcome of an internal selection.
type selectedMappings struct {
	// configs are the internal mappings to use, in lexical order of name.
	configs []*config.MappingConfig
	// notSyncable are the internal mappings skipped under sync because they are not syncable.
	notSyncable []string
}

// normalizeSelectors drops the duplicates of values, the list of the field at path, and rejects
// blank elements.
func normalizeSelectors(path string, values []string) ([]string, error) {
	selectors := make([]string, 0, len(values))
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			return nil, fmt.Errorf("%w in %s", errEmptyMappingName, path)
		}
		if !slices.Contains(selectors, value) {
			selectors = append(selectors, value)
		}
	}
	return selectors, nil
}

// unknownMappingError reports a selector of the list at path naming no internal mapping of source.
// When the name matches an external mapping, the error says the selection does not apply to it.
func unknownMappingError(path, source, name string, internalNames, externalNames []string) error {
	hint := ""
	if slices.Contains(externalNames, name) {
		hint = fmt.Sprintf("; %q is an external mapping of %s, and those are always loaded in full: include and exclude apply to internal mappings only",
			name, mappingsFilesPath)
	}
	return fmt.Errorf("%w %q in %s: the internal mappings of %s are %s%s", mappings.ErrUnknownMapping, name, path, source, strings.Join(internalNames, ", "), hint)
}

// selectInternalMappings applies the selection to internal, the internal mappings of source. The
// result is the included mappings minus the excluded ones. Under sync, a non-syncable mapping
// named explicitly in the include list is an error, while one reached through 'all' is skipped.
func selectInternalMappings(log logger.Logger, source string, selection internalSelection, internal []*config.MappingConfig, externalNames []string, syncOnly bool) (selectedMappings, error) {
	include, err := normalizeSelectors(mappingsIncludePath, selection.include)
	if err != nil {
		return selectedMappings{}, err
	}
	exclude, err := normalizeSelectors(mappingsExcludePath, selection.exclude)
	if err != nil {
		return selectedMappings{}, err
	}

	internalNames := make([]string, 0, len(internal))
	byName := make(map[string]*config.MappingConfig, len(internal))
	for _, mapping := range internal {
		internalNames = append(internalNames, mapping.Name)
		byName[mapping.Name] = mapping
	}
	slices.Sort(internalNames)

	selected, explicit, err := includedNames(source, include, internalNames, externalNames)
	if err != nil {
		return selectedMappings{}, err
	}

	if err := checkExcludedNames(log, source, exclude, selection.excludeSet, selection.includeSet, selected, internalNames, externalNames); err != nil {
		return selectedMappings{}, err
	}

	result := selectedMappings{configs: make([]*config.MappingConfig, 0, len(selected))}
	for _, name := range selected {
		if slices.Contains(exclude, name) {
			continue
		}

		mapping := byName[name]
		if syncOnly && !mapping.IsSyncable() {
			if explicit {
				return selectedMappings{}, fmt.Errorf("%w: internal mapping %q cannot be produced by sync: remove it from %s", errNotSyncableMapping, name, mappingsIncludePath)
			}
			result.notSyncable = append(result.notSyncable, name)
			continue
		}
		result.configs = append(result.configs, mapping)
	}
	return result, nil
}

// checkExcludedNames validates the exclude list against internalNames and warns when it has no
// effect: without an include list, or for a name the include list did not select.
func checkExcludedNames(log logger.Logger, source string, exclude []string, excludeSet, includeSet bool, selected, internalNames, externalNames []string) error {
	if slices.Contains(exclude, allMappingsSelector) {
		return errExcludeAllMappings
	}
	for _, name := range exclude {
		if !slices.Contains(internalNames, name) {
			return unknownMappingError(mappingsExcludePath, source, name, internalNames, externalNames)
		}
	}

	if excludeSet && !includeSet {
		log.Warn(mappingsExcludePath + " without " + mappingsIncludePath + " selects no internal mapping")
		return nil
	}
	for _, name := range exclude {
		if !slices.Contains(selected, name) {
			log.Warn("excluded internal mapping was not selected", "mapping", name)
		}
	}
	return nil
}

// includedNames resolves the include list against internalNames, in lexical order. explicit
// reports whether the names were listed one by one rather than reached through 'all'.
func includedNames(source string, include, internalNames, externalNames []string) ([]string, bool, error) {
	if slices.Contains(include, allMappingsSelector) {
		if len(include) > 1 {
			return nil, false, fmt.Errorf("%w in %s", errAllWithOtherMappings, mappingsIncludePath)
		}
		return internalNames, false, nil
	}

	for _, name := range include {
		if !slices.Contains(internalNames, name) {
			return nil, false, unknownMappingError(mappingsIncludePath, source, name, internalNames, externalNames)
		}
	}
	selected := slices.Clone(include)
	slices.Sort(selected)
	return selected, true, nil
}
