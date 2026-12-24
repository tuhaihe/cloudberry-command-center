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

package usage

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// roleGroups has the groups of each database role, direct or through another
// group. PostgreSQL's own pg_* groups are left out.
type roleGroups map[string][]string

func (s *Service) roleGroups(ctx context.Context) (roleGroups, error) {
	direct, err := s.roles(ctx)
	if err != nil {
		return nil, fmt.Errorf("read role groups: %w", err)
	}
	return expandRoleGroups(direct), nil
}

func expandRoleGroups(direct map[string][]string) roleGroups {
	all := make(roleGroups, len(direct))
	for role := range direct {
		seen := map[string]bool{role: true}
		queue := []string{role}
		var groups []string
		for len(queue) > 0 {
			for _, group := range direct[queue[0]] {
				if seen[group] || strings.HasPrefix(group, "pg_") {
					continue
				}
				seen[group] = true
				groups = append(groups, group)
				queue = append(queue, group)
			}
			queue = queue[1:]
		}
		slices.Sort(groups)
		all[role] = groups
	}
	// A group can also log in and run queries. They belong to the group.
	for _, groups := range direct {
		for _, group := range groups {
			if !strings.HasPrefix(group, "pg_") && !slices.Contains(all[group], group) {
				all[group] = append([]string{group}, all[group]...)
			}
		}
	}
	return all
}

func (g roleGroups) members(group string) []string {
	users := []string{}
	for role, groups := range g {
		if slices.Contains(groups, group) {
			users = append(users, role)
		}
	}
	slices.Sort(users)
	return users
}

// grouped returns all roles that are in a group.
func (g roleGroups) grouped() []string {
	users := []string{}
	for role, groups := range g {
		if len(groups) > 0 {
			users = append(users, role)
		}
	}
	slices.Sort(users)
	return users
}
