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

package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/apache/cloudberry-command-center/internal/app"
	"github.com/apache/cloudberry-command-center/internal/grpc"
	"github.com/apache/cloudberry-command-center/internal/operations"
	"github.com/spf13/pflag"
)

const (
	flagNameConfigPath = "config-path"
)

var (
	configPathValue *string
)

const configFile string = "cloudberry-command-center.yaml"

func registerConfigPathFlag(set *pflag.FlagSet) {
	configPathValue = set.String(flagNameConfigPath, "", "Path where to look for configuration files")
}

func main() {
	// Command Center starts itself like this to run a utility of the cluster.
	if len(os.Args) == 3 && os.Args[1] == operations.SupervisorCommand {
		if err := operations.Supervise(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	ctxC, ctxCancelF := context.WithCancel(context.Background())

	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt)
	go func() {
		for sig := range c {
			// sig is a ^C, handle it
			fmt.Printf("got signal %v - exiting \n", sig)
			ctxCancelF()
			os.Exit(1)
		}
	}()

	registerConfigPathFlag(pflag.CommandLine)
	var schema schemaFlags
	registerSchemaCLIFlags(pflag.CommandLine, &schema)
	var hostCheck hostCheckFlags
	registerHostCheckFlags(pflag.CommandLine, &hostCheck)
	pflag.Parse()

	if hostCheck.run {
		os.Exit(runHostCheck(ctxC, hostCheck, grpc.CollectLocalHost, os.Stdout, os.Stderr))
	}
	schema.configPath = filepath.Join(*configPathValue, configFile)
	if schema.schemaCommandRequested() {
		os.Exit(runSchemaCLI(ctxC, schema, productionSchemaCLIDeps()))
	}
	if exit, ok := maybeRunDumpOnlyFromConfig(schema, productionSchemaCLIDeps()); ok {
		os.Exit(exit)
	}

	for {
		configPath := filepath.Join(*configPathValue, configFile)
		err := app.Run(ctxC, configPath)
		if err != nil {
			fmt.Println(err)
		}
		select {
		case <-ctxC.Done():
			os.Exit(1)
		default:
			time.Sleep(time.Second * 1)
		}
	}
}
