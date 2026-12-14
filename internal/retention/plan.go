// Package retention은 삭제 실행 없이 안전한 정리 후보를 계산합니다.
package retention

import (
	"fmt"
	"sort"
	"time"
	"volume-backup-manager/internal/config"
)

type Backup struct {
	ID       string
	Scope    string // 대상·원본 볼륨·보호 범위 세대를 결합한 구분값입니다.
	Parent   string
	Created  time.Time // 실제 데이터 시점을 사용합니다.
	Verified bool
	Hold     bool
}
type Plan struct {
	Protected  []string
	Candidates []string
}

func Build(scope string, records []Backup, policy config.Retention, latest string, now time.Time) (Plan, error) {
	var p Plan
	if scope == "" {
		return p, fmt.Errorf("보호 범위 식별자가 필요합니다")
	}
	if policy.FullCount < 0 || policy.Days < 0 || (policy.FullCount > 0 && policy.Days > 0) {
		return p, fmt.Errorf("보존 정책이 올바르지 않습니다")
	}
	byID := map[string]Backup{}
	var newest Backup
	for _, b := range records {
		if b.ID == "" || b.Scope != scope || b.Created.IsZero() || b.Created.After(now) {
			return p, fmt.Errorf("백업 식별자·보호 범위·시점이 올바르지 않습니다")
		}
		if _, exists := byID[b.ID]; exists {
			return p, fmt.Errorf("백업 식별자가 중복됐습니다")
		}
		byID[b.ID] = b
		if b.Verified && (newest.ID == "" || b.Created.After(newest.Created) || (b.Created.Equal(newest.Created) && b.ID > newest.ID)) {
			newest = b
		}
	}
	if newest.ID == "" || newest.ID != latest {
		return p, fmt.Errorf("최신 정상 백업 검증 확인 전 정리를 계산하지 않습니다")
	}
	roots := map[string]string{}
	for _, b := range records {
		seen := map[string]bool{}
		cursor := b.ID
		for {
			current, ok := byID[cursor]
			if !ok || seen[cursor] {
				return p, fmt.Errorf("증분 부모의 누락 또는 순환이 있습니다")
			}
			seen[cursor] = true
			if current.Parent == "" {
				roots[b.ID] = cursor
				break
			}
			parent, ok := byID[current.Parent]
			if !ok || parent.Created.After(current.Created) {
				return p, fmt.Errorf("부모 시점 또는 식별자가 올바르지 않습니다")
			}
			if current.Verified && !parent.Verified {
				return p, fmt.Errorf("정상 증분의 부모가 검증되지 않았습니다")
			}
			cursor = current.Parent
		}
	}
	protected := map[string]bool{latest: true}
	var fulls []Backup
	for _, b := range records {
		if !b.Verified || b.Hold || (policy.FullCount == 0 && policy.Days == 0) {
			protected[b.ID] = true
		}
		if b.Verified && b.Parent == "" {
			fulls = append(fulls, b)
		}
		if policy.Days > 0 && !b.Created.Before(now.AddDate(0, 0, -policy.Days)) {
			protected[b.ID] = true
		}
	}
	sort.Slice(fulls, func(i, j int) bool {
		if fulls[i].Created.Equal(fulls[j].Created) {
			return fulls[i].ID > fulls[j].ID
		}
		return fulls[i].Created.After(fulls[j].Created)
	})
	selected := map[string]bool{}
	for i, b := range fulls {
		if i < policy.FullCount {
			selected[b.ID] = true
		}
	}
	for _, b := range records {
		if selected[roots[b.ID]] {
			protected[b.ID] = true
		}
	}
	// 최신 백업과 보존 대상의 부모를 모두 보호합니다.
	for id := range protected {
		for cursor := byID[id].Parent; cursor != ""; cursor = byID[cursor].Parent {
			protected[cursor] = true
		}
	}
	candidates := map[string]bool{}
	for id := range byID {
		if protected[id] {
			p.Protected = append(p.Protected, id)
		} else {
			candidates[id] = true
		}
	}
	sort.Strings(p.Protected)
	for len(candidates) > 0 {
		var leaves []string
		for id := range candidates {
			hasChild := false
			for other := range candidates {
				if byID[other].Parent == id {
					hasChild = true
					break
				}
			}
			if !hasChild {
				leaves = append(leaves, id)
			}
		}
		sort.Strings(leaves)
		for _, id := range leaves {
			p.Candidates = append(p.Candidates, id)
			delete(candidates, id)
		}
	}
	return p, nil
}
