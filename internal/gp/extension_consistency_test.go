// Licensed to the Apache Software Foundation (ASF) under one or more
// contributor license agreements. See the NOTICE file distributed
// with this work for additional information regarding copyright
// ownership. The ASF licenses this file to You under the Apache
// License, Version 2.0 (the "License"); you may not use this file
// except in compliance with the License. You may obtain a copy of the
// License at
//
//    http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
// implied. See the License for the specific language governing
// permissions and limitations under the License.

package gp

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCompareExtensions(t *testing.T) {
	hosts := map[int]string{-1: "cdw", 0: "sdw1", 1: "sdw1", 2: "sdw2"}
	require.Equal(t, []string{"0", "2"}, oneSegmentPerHost(hosts))

	files := []extensionVersionRow{
		{-1, "good", "1.0"}, {0, "good", "1.0"}, {2, "good", "1.0"},
		{-1, "older", "1.1"}, {0, "older", "1.1"}, {2, "older", "1.0"},
		{-1, "nofiles", "1.0"}, {0, "nofiles", "1.0"},
		{-1, "partial", "1.0"}, {0, "partial", "1.0"}, {2, "partial", "1.0"},
		{-1, "notinstalled", "1.0"},
	}
	catalog := make([]extensionVersionRow, 0)
	for segment := -1; segment <= 2; segment++ {
		for _, name := range []string{"good", "older", "nofiles"} {
			catalog = append(catalog, extensionVersionRow{segment, name, "1.0"})
		}
	}
	catalog = append(catalog,
		extensionVersionRow{-1, "partial", "1.0"}, extensionVersionRow{2, "partial", "0.9"})

	got := compareExtensions(hosts, files, map[string][]extensionVersionRow{
		"db2": {{-1, "good", "1.0"}, {0, "good", "1.0"}, {1, "good", "1.0"}, {2, "good", "1.0"}},
		"db1": catalog,
	})

	require.Equal(t, []string{"cdw", "sdw1", "sdw2"}, got.Hosts)
	byName := make(map[string]ExtensionCheck)
	for _, check := range got.Extensions {
		byName[check.Name] = check
	}
	require.Len(t, byName, 4)
	require.Empty(t, byName["good"].Problems)
	require.Equal(t, []string{"db1", "db2"}, byName["good"].Databases)
	require.Equal(t, []ExtensionProblem{{"sdw2", "extension files have version 1.0, the coordinator has 1.1"}}, byName["older"].Problems)
	require.Equal(t, []ExtensionProblem{{"sdw2", "extension files are missing"}}, byName["nofiles"].Problems)
	require.Equal(t, map[string]string{"cdw": "1.0", "sdw1": "1.0", "sdw2": ""}, byName["nofiles"].VersionsByHost)
	// Both segments of sdw1 lack it; the host is named once.
	require.Equal(t, []ExtensionProblem{
		{"sdw1", "not in the catalog of database db1"},
		{"sdw2", "version 0.9 in the catalog of database db1, the coordinator has 1.0"},
	}, byName["partial"].Problems)
}

func TestCompareExtensionsOnASingleHost(t *testing.T) {
	got := compareExtensions(map[int]string{-1: "one", 0: "one"},
		[]extensionVersionRow{{-1, "good", "1.0"}, {0, "good", "1.0"}},
		map[string][]extensionVersionRow{"db": {{-1, "good", "1.0"}, {0, "good", "1.0"}, {-1, "gone", "1.0"}, {0, "gone", "1.0"}}})
	require.Equal(t, []string{"one"}, got.Hosts)
	require.Equal(t, "gone", got.Extensions[0].Name)
	require.Equal(t, []ExtensionProblem{{"one", "extension files are missing"}}, got.Extensions[0].Problems)
	require.Empty(t, got.Extensions[1].Problems)
}
