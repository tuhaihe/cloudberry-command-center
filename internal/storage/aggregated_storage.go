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

package storage

import (
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"sync"
	"time"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/metrics"
	"github.com/apache/cloudberry-command-center/internal/utils"
	"go.uber.org/zap"
)

type (
	RefKey struct {
		UserName     string
		DatabaseName string
		StartTime    time.Time
		EndTime      time.Time
	}

	AggKey struct {
		QueryID      uint64
		PlanID       uint64
		UserName     string
		DatabaseName string
		Rsgname      string
		// Application is not valid when the name is not known.
		Application sql.NullString
		StartTime   time.Time
		EndTime     time.Time
	}

	AggVal struct {
		QueryText         string
		PlanText          string
		TemplateQueryText string
		TemplatePlanText  string
		PlanJson          string
		AnalyzeJson       string
		TotalMetrics      *pbc.GPMetrics
		QueryKey          *pbc.QueryKey
		AggTimes          *pbc.AggregatedMetrics
		Usage             *pbm.UsageStat
		QueryLock         sync.RWMutex
	}
	AggMapRef map[RefKey]int

	AggMap map[AggKey]*AggVal
)

type (
	AggregatedStorage struct {
		mx                *sync.RWMutex
		aggQueries        AggMap
		aggQueriesRef     AggMapRef
		truncInterval     time.Duration
		maxQueriesPerUser int
		log               *zap.SugaredLogger
	}
)

type AOption func(*AggregatedStorage)

func NewConfiguredAggregatedStorage(log *zap.SugaredLogger, cfg *config.Config) *AggregatedStorage {
	return NewAggregatedStorage(log, WithTruncInterval(cfg.ShortAggInterval), WithMaxQueriesPerUSer(int(cfg.MaxShortQueriesPerUser)))
}

func NewAggregatedStorage(log *zap.SugaredLogger, opts ...AOption) *AggregatedStorage {
	const (
		defaultTruncInterval     = 10 * time.Minute
		defaultMaxQueriesPerUser = 500
	)

	a := &AggregatedStorage{
		mx:                &sync.RWMutex{},
		aggQueries:        make(AggMap),
		aggQueriesRef:     make(AggMapRef),
		log:               log,
		truncInterval:     defaultTruncInterval,
		maxQueriesPerUser: defaultMaxQueriesPerUser,
	}

	for _, o := range opts {
		o(a)
	}

	return a
}

func WithTruncInterval(interval time.Duration) AOption {
	return func(s *AggregatedStorage) {
		s.truncInterval = interval
	}
}

func WithMaxQueriesPerUSer(maxQueriesPerUser int) AOption {
	return func(s *AggregatedStorage) {
		s.maxQueriesPerUser = maxQueriesPerUser
	}
}

var CurrentTime = time.Now

// hash identifies the parts of the key that the sorting key of the history
// table does not have. Without it, ClickHouse takes two rows for duplicates.
func (k AggKey) hash() uint64 {
	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%q %t %q", k.Rsgname, k.Application.Valid, k.Application.String)
	return h.Sum64()
}

// bucketFor returns the interval that a query belongs to: the one in which it
// ended. Queries that ended long ago go to the current interval, because their
// own one may be written at any moment.
func (a *AggregatedStorage) bucketFor(end time.Time) (time.Time, time.Time) {
	start, stop := a.GetCurrentInterval()
	if end.Before(start) && CurrentTime().Sub(end) < a.truncInterval/2 {
		return start.Add(-a.truncInterval), start
	}
	return start, stop
}

func (a *AggregatedStorage) GetCurrentInterval() (time.Time, time.Time) {
	currTime := CurrentTime()
	return currTime.Truncate(a.truncInterval), currTime.Truncate(a.truncInterval).Add(a.truncInterval)
}

func (a *AggregatedStorage) ArchiveAggQuery(ctx context.Context, queryChan chan *pbm.QueryStatWrite, clusterID string, hostname string) error {
	for {
		start := time.Now()
		select {
		case <-ctx.Done():
			return fmt.Errorf("done context with %w", ctx.Err())

		default:
			startI, _ := a.GetCurrentInterval()
			a.mx.Lock()
			for key, val := range a.aggQueries {
				if key.EndTime.Before(startI) && startI.Sub(key.EndTime) >= a.truncInterval {
					val.QueryLock.RLock()
					collectTime := start
					if !key.EndTime.IsZero() {
						collectTime = key.EndTime
					}
					stat := &pbm.QueryStatWrite{QueryKey: val.QueryKey,
						ClusterId:   clusterID,
						CollectTime: utils.GetTimeAsString(collectTime),
						Hostname:    hostname,
						StatKind:    pbm.StatKind_SK_AGGREGATED,
						QueryInfo: &pbc.QueryInfo{
							QueryId:           key.QueryID,
							PlanId:            key.PlanID,
							UserName:          key.UserName,
							DatabaseName:      key.DatabaseName,
							QueryText:         val.QueryText,
							PlanText:          val.PlanText,
							TemplateQueryText: val.TemplateQueryText,
							TemplatePlanText:  val.TemplatePlanText,
							PlanJson:          val.PlanJson,
							AnalyzeJson:       val.AnalyzeJson,
							Rsgname:           key.Rsgname,
						},
						StartTime:         utils.GetTimeAsString(key.StartTime),
						EndTime:           utils.GetTimeAsString(key.EndTime),
						QueryStatus:       pbc.QueryStatus_QUERY_STATUS_DONE,
						TotalQueryMetrics: val.TotalMetrics,
						AggregatedMetrics: val.AggTimes,
						Usage:             val.Usage,
						AggKey:            key.hash()}
					if key.Application.Valid {
						stat.Usage.ApplicationName = &key.Application.String
					}
					a.log.Debugf("Send and delete aggregate query %v", key)
					// once again check done context
					select {
					case <-ctx.Done():
						val.QueryLock.RUnlock()
						a.mx.Unlock()
						return fmt.Errorf("done context with %w", ctx.Err())
					default:
						queryChan <- stat
					}
					val.QueryLock.RUnlock()
					delete(a.aggQueries, key)
					refKey := RefKey{UserName: key.UserName, DatabaseName: key.DatabaseName, StartTime: key.StartTime, EndTime: key.EndTime}
					_, okR := a.aggQueriesRef[refKey]
					if okR {
						delete(a.aggQueriesRef, refKey)
					}
				}
			}
			a.mx.Unlock()
		}
		err := utils.Delay(ctx, a.truncInterval-time.Since(start))
		if err != nil {
			return err
		}
	}
}

func (a *AggregatedStorage) AggQuery(qT *pbm.TotalQueryData) error {
	if qT.QueryStat == nil {
		return fmt.Errorf("queryStat is nil")
	}
	startI, endI := a.bucketFor(utils.GetTimeForTimestamp(qT.QueryStat.EndTime))
	if qT.QueryStat.QueryInfo == nil {
		return fmt.Errorf("empty QueryInfo for %v", qT.QueryStat.QueryKey)
	}
	sKey := AggKey{
		QueryID:      qT.QueryStat.QueryInfo.QueryId,
		PlanID:       qT.QueryStat.QueryInfo.PlanId,
		UserName:     qT.QueryStat.QueryInfo.UserName,
		DatabaseName: qT.QueryStat.QueryInfo.DatabaseName,
		Rsgname:      qT.QueryStat.QueryInfo.Rsgname,
		StartTime:    startI,
		EndTime:      endI,
	}
	usage := qT.QueryStat.GetUsage()
	if usage != nil && usage.ApplicationName != nil {
		sKey.Application = sql.NullString{String: usage.GetApplicationName(), Valid: true}
	}
	rKey := RefKey{
		UserName:     qT.QueryStat.QueryInfo.UserName,
		DatabaseName: qT.QueryStat.QueryInfo.DatabaseName,
		StartTime:    startI,
		EndTime:      endI,
	}
	a.mx.RLock()
	aVal, okAgg := a.aggQueries[sKey]
	aggR, okR := a.aggQueriesRef[rKey]
	a.mx.RUnlock()

	timeToCheck := startI.Add(-a.truncInterval)
	endTime := utils.GetTimeForTimestamp(qT.QueryStat.EndTime)
	startTime := utils.GetTimeForTimestamp(qT.QueryStat.StartTime)
	if !okAgg && endTime.Before(timeToCheck) {
		// report that we aggregate old data, but do not drop records - go further
		a.log.Infof("interval for %v most probably was deleted and we aggregate in current interval", endTime)
	}
	if !okAgg {
		aValNew := &AggVal{
			QueryText:    qT.QueryStat.QueryInfo.QueryText,
			PlanText:     qT.QueryStat.QueryInfo.PlanText,
			PlanJson:     qT.QueryStat.QueryInfo.PlanJson,
			AnalyzeJson:  qT.QueryStat.QueryInfo.AnalyzeJson,
			TotalMetrics: &pbc.GPMetrics{},
			AggTimes:     &pbc.AggregatedMetrics{},
			Usage:        &pbm.UsageStat{},
			QueryKey:     qT.QueryStat.QueryKey,
		}
		a.mx.Lock()
		// check once again
		aVal, okAgg = a.aggQueries[sKey]
		// if still not inserted - insert
		if !okAgg {
			if !okR {
				aggR = 0
				a.aggQueriesRef[rKey] = aggR
			}
			if aggR > a.maxQueriesPerUser {
				sKey.QueryID = 0
				sKey.PlanID = 0
				if aggR > 2*a.maxQueriesPerUser {
					// Some clients use a new application name for every connection.
					sKey.Application = sql.NullString{}
				}
				aVal, okAgg = a.aggQueries[sKey]
				if !okAgg {
					aVal = &AggVal{
						QueryText:         "Other queries",
						PlanText:          "Other queries",
						TemplateQueryText: "Other queries",
						TemplatePlanText:  "Other queries",
						TotalMetrics:      &pbc.GPMetrics{},
						AggTimes:          &pbc.AggregatedMetrics{},
						Usage:             &pbm.UsageStat{},
						QueryKey:          qT.QueryStat.QueryKey,
					}
					a.aggQueries[sKey] = aVal
					a.aggQueriesRef[rKey] += 1
				}
			} else {
				aVal = aValNew
				a.aggQueries[sKey] = aVal
				a.aggQueriesRef[rKey] += 1
			}
		}
		a.mx.Unlock()
	}
	aVal.QueryLock.Lock()
	defer aVal.QueryLock.Unlock()
	// the first event of a bucket may arrive without JSON plans (analyze below min_analyze_time), keep the first non-empty ones
	if aVal.PlanJson == "" {
		aVal.PlanJson = qT.QueryStat.QueryInfo.PlanJson
	}
	if aVal.AnalyzeJson == "" {
		aVal.AnalyzeJson = qT.QueryStat.QueryInfo.AnalyzeJson
	}
	intermediateResults := make(map[MapAggregateKey]uint64, 0)
	err := GroupGPMetrics(aVal.TotalMetrics, qT.QueryStat.TotalQueryMetrics, AggMax, "hostname", intermediateResults)
	if err != nil {
		return err
	}
	err = GroupAggMetrics(aVal.AggTimes, endTime.Sub(startTime))
	if err != nil {
		return err
	}
	aVal.Usage.Statements += usage.GetStatements()
	aVal.Usage.RunSeconds += usage.GetRunSeconds()
	aVal.Usage.QueueSeconds += usage.GetQueueSeconds()
	aVal.Usage.Errors += usage.GetErrors()
	aVal.Usage.Canceled += usage.GetCanceled()
	aVal.Usage.CpuSeconds += usage.GetCpuSeconds()
	aVal.Usage.ReadBytes += usage.GetReadBytes()
	aVal.Usage.WriteBytes += usage.GetWriteBytes()
	aVal.Usage.SpillBytes += usage.GetSpillBytes()
	if aVal.AggTimes.Calls > 1 && aVal.QueryKey != nil && qT.QueryStat.QueryKey != nil {
		if aVal.QueryKey.Ssid != qT.QueryStat.QueryKey.Ssid || aVal.QueryKey.Ccnt != qT.QueryStat.QueryKey.Ccnt {
			aVal.QueryKey = &pbc.QueryKey{}
		}
	}
	if metrics.AgentMetrics != nil {
		metrics.AgentMetrics.NewAggregatedQueries.Inc()
		a.mx.RLock()
		defer a.mx.RUnlock()
		metrics.AgentMetrics.AggregatedQueries.Set(float64(len(a.aggQueries)))
	}
	return nil
}

func (a *AggregatedStorage) All() AggMap {
	return a.aggQueries
}

func (a *AggregatedStorage) GetTruncInterval() time.Duration {
	return a.truncInterval
}
