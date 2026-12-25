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

package logerrors

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPageOffset(t *testing.T) {
	for _, test := range []struct{ number, size, total, want int }{
		{1, 20, 0, 0}, {1, 20, 5, 0}, {2, 20, 40, 20}, {3, 20, 40, 20}, {9, 20, 41, 40},
	} {
		assert.Equal(t, test.want, Page{Number: test.number, Size: test.size}.Offset(test.total), "%+v", test)
	}
}
