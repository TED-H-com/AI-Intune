package installstate

import "time"

// Intent 是一個 scope 上、一個資源的最後一筆安裝意圖。
//
// ⚠ 這裡刻意不帶機器名字，也不帶「裝到了沒有」。名字要從名冊來，執行的那一半
// 在 jobs 上；把它們塞進同一個查詢，就等於讓「有意圖的」變成分母，而這份報告
// 真正要看見的是**沒有意圖的那幾台**。
type Intent struct {
	ScopeType    string `json:"scope_type"` // "machine" 或 "channel"
	ScopeID      string `json:"scope_id"`
	ResourceKind string `json:"resource_kind"`
	ResourceID   string `json:"resource_id"`
	DesiredID    string `json:"desired_id"`
	Revision     int64  `json:"revision"`
	// Kind 是 spec 的 kind，永遠不會是 "noop"。
	Kind string `json:"kind"`
	// Version 是 spec 自己講的版號；沒講就是空字串，那是一個要照實顯示的狀態，
	// 不是可以拿別的欄位補上去的空格。
	Version   string    `json:"version,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by"`
}

// Resource 是帳本上的資源身分。
type Resource struct {
	Kind string
	ID   string
}

// Name 是畫面上那個名字。kind 跟 id 一樣的時候（openclaw:openclaw）只講一次。
func (k Resource) Name() string {
	if k.Kind == k.ID {
		return k.ID
	}
	return k.Kind + "/" + k.ID
}

type scope struct {
	kind, id string
}

// IntentIndex groups the latest assignments by scope for repeated lookups.
type IntentIndex map[scope][]Intent

// IndexIntents indexes a fleet or a single device's candidate assignments.
func IndexIntents(intents []Intent) IntentIndex {
	index := make(IntentIndex, len(intents))
	for _, intent := range intents {
		key := scope{intent.ScopeType, intent.ScopeID}
		index[key] = append(index[key], intent)
	}
	return index
}

// Resolve 算出每一台機器對每一個資源，最後被叫去裝的是哪一筆。
//
// ⚠⚠ 誰贏由 **revision** 決定，不是「machine scope 蓋過 channel scope」。
// createDesiredStateTx 的計數器 key 是資源不是 scope，就是為了讓兩個 scope 永遠比得
// 出先後；agent 的 MaxSeen 擋降版用的是同一條規則。這裡再發明一套優先序的話，畫面上
// 講的那一筆會跟機器實際收到的那一筆是兩個答案。
func (index IntentIndex) Resolve(machineID, channel string) map[Resource]Intent {
	var out map[Resource]Intent
	// Machine scope wins ties. Only a higher revision can replace it.
	for _, key := range []scope{{"machine", machineID}, {"channel", channel}} {
		if key.id == "" {
			continue
		}
		for _, intent := range index[key] {
			resource := Resource{Kind: intent.ResourceKind, ID: intent.ResourceID}
			if current, ok := out[resource]; ok && current.Revision >= intent.Revision {
				continue
			}
			if out == nil {
				out = make(map[Resource]Intent)
			}
			out[resource] = intent
		}
	}
	return out
}
