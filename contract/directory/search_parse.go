// 本文件是目录搜索请求的严格解码层（仅标准库）。
//
// 设计基线 §4.2：「Go 解码需在重复键丢失前检查原始 JSON，限制大小与深度后再绑定」。
// 标准 encoding/json 会静默丢重复键、忽略未知字段、把 null 与缺省混为一谈，因此这里先用
// token 级的严格扫描（保序、查重）把原始字节读成通用值树，再按资源 schema 校验，最后才
// 用 json.Unmarshal 绑定到强类型结构。
package directory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// ---------------------------------------------------------------------------
// 公共入口
// ---------------------------------------------------------------------------

// ParseMemberSearchReq 严格解析 members/search 请求体。
func ParseMemberSearchReq(raw []byte) (*MemberSearchReq, error) {
	if err := checkRequestSize(raw); err != nil {
		return nil, err
	}
	root, err := decodeStrictRaw(raw)
	if err != nil {
		return nil, err
	}
	fields, err := expectObject(root, "request")
	if err != nil {
		return nil, err
	}
	if err := rejectUnknown(fields, "request", "filter", "expand", "sort", "page"); err != nil {
		return nil, err
	}
	b := &filterBudget{}
	if v, ok := fields["filter"]; ok {
		if err := validateMemberNode(v, 1, b); err != nil {
			return nil, err
		}
	}
	if v, ok := fields["expand"]; ok {
		if err := validateEnumArray(v, "expand", memberExpandValues()); err != nil {
			return nil, err
		}
	}
	if v, ok := fields["sort"]; ok {
		if err := validateSort(v, "sort", memberSortFields()); err != nil {
			return nil, err
		}
	}
	if v, ok := fields["page"]; ok {
		if err := validatePage(v); err != nil {
			return nil, err
		}
	}
	req := &MemberSearchReq{}
	if err := unmarshalStrict(raw, req); err != nil {
		return nil, normalizeBindError(err)
	}
	return req, nil
}

// ParseDepartmentSearchReq 严格解析 departments/search 请求体。
func ParseDepartmentSearchReq(raw []byte) (*DepartmentSearchReq, error) {
	if err := checkRequestSize(raw); err != nil {
		return nil, err
	}
	root, err := decodeStrictRaw(raw)
	if err != nil {
		return nil, err
	}
	fields, err := expectObject(root, "request")
	if err != nil {
		return nil, err
	}
	if err := rejectUnknown(fields, "request", "filter", "expand", "sort", "page"); err != nil {
		return nil, err
	}
	b := &filterBudget{}
	if v, ok := fields["filter"]; ok {
		if err := validateDepartmentNode(v, 1, b); err != nil {
			return nil, err
		}
	}
	if v, ok := fields["expand"]; ok {
		if err := validateEnumArray(v, "expand", departmentExpandValues()); err != nil {
			return nil, err
		}
	}
	if v, ok := fields["sort"]; ok {
		if err := validateSort(v, "sort", defaultSortFields()); err != nil {
			return nil, err
		}
	}
	if v, ok := fields["page"]; ok {
		if err := validatePage(v); err != nil {
			return nil, err
		}
	}
	req := &DepartmentSearchReq{}
	if err := unmarshalStrict(raw, req); err != nil {
		return nil, normalizeBindError(err)
	}
	return req, nil
}

// ParseRoleSearchReq 严格解析 roles/search 请求体。
func ParseRoleSearchReq(raw []byte) (*RoleSearchReq, error) {
	if err := checkRequestSize(raw); err != nil {
		return nil, err
	}
	root, err := decodeStrictRaw(raw)
	if err != nil {
		return nil, err
	}
	fields, err := expectObject(root, "request")
	if err != nil {
		return nil, err
	}
	if err := rejectUnknown(fields, "request", "filter", "sort", "page"); err != nil {
		return nil, err
	}
	b := &filterBudget{}
	if v, ok := fields["filter"]; ok {
		if err := validateRoleNode(v, 1, b); err != nil {
			return nil, err
		}
	}
	if v, ok := fields["sort"]; ok {
		if err := validateSort(v, "sort", defaultSortFields()); err != nil {
			return nil, err
		}
	}
	if v, ok := fields["page"]; ok {
		if err := validatePage(v); err != nil {
			return nil, err
		}
	}
	req := &RoleSearchReq{}
	if err := unmarshalStrict(raw, req); err != nil {
		return nil, normalizeBindError(err)
	}
	return req, nil
}

// ParseDepartmentMembershipSearchReq 严格解析 department-memberships/search 请求体。
func ParseDepartmentMembershipSearchReq(raw []byte) (*DepartmentMembershipSearchReq, error) {
	if err := checkRequestSize(raw); err != nil {
		return nil, err
	}
	root, err := decodeStrictRaw(raw)
	if err != nil {
		return nil, err
	}
	fields, err := expectObject(root, "request")
	if err != nil {
		return nil, err
	}
	if err := rejectUnknown(fields, "request", "filter", "expand", "sort", "page"); err != nil {
		return nil, err
	}
	b := &filterBudget{}
	if v, ok := fields["filter"]; ok {
		if err := validateDepartmentMembershipNode(v, 1, b); err != nil {
			return nil, err
		}
	}
	if v, ok := fields["expand"]; ok {
		if err := validateEnumArray(v, "expand", departmentMembershipExpandValues()); err != nil {
			return nil, err
		}
	}
	if v, ok := fields["sort"]; ok {
		if err := validateSort(v, "sort", defaultSortFields()); err != nil {
			return nil, err
		}
	}
	if v, ok := fields["page"]; ok {
		if err := validatePage(v); err != nil {
			return nil, err
		}
	}
	req := &DepartmentMembershipSearchReq{}
	if err := unmarshalStrict(raw, req); err != nil {
		return nil, normalizeBindError(err)
	}
	return req, nil
}

// ParseRoleAssignmentSearchReq 严格解析 role-assignments/search 请求体。
func ParseRoleAssignmentSearchReq(raw []byte) (*RoleAssignmentSearchReq, error) {
	if err := checkRequestSize(raw); err != nil {
		return nil, err
	}
	root, err := decodeStrictRaw(raw)
	if err != nil {
		return nil, err
	}
	fields, err := expectObject(root, "request")
	if err != nil {
		return nil, err
	}
	if err := rejectUnknown(fields, "request", "filter", "expand", "sort", "page"); err != nil {
		return nil, err
	}
	b := &filterBudget{}
	if v, ok := fields["filter"]; ok {
		if err := validateRoleAssignmentNode(v, 1, b); err != nil {
			return nil, err
		}
	}
	if v, ok := fields["expand"]; ok {
		if err := validateEnumArray(v, "expand", roleAssignmentExpandValues()); err != nil {
			return nil, err
		}
	}
	if v, ok := fields["sort"]; ok {
		if err := validateSort(v, "sort", defaultSortFields()); err != nil {
			return nil, err
		}
	}
	if v, ok := fields["page"]; ok {
		if err := validatePage(v); err != nil {
			return nil, err
		}
	}
	req := &RoleAssignmentSearchReq{}
	if err := unmarshalStrict(raw, req); err != nil {
		return nil, normalizeBindError(err)
	}
	return req, nil
}

// ---------------------------------------------------------------------------
// 错误载体
// ---------------------------------------------------------------------------

func invalidFilter(format string, args ...any) *SearchError {
	return &SearchError{Code: SearchErrorInvalidFilter, Msg: fmt.Sprintf(format, args...)}
}

func tooComplex(format string, args ...any) *SearchError {
	return &SearchError{Code: SearchErrorQueryTooComplex, Msg: fmt.Sprintf(format, args...)}
}

// normalizeBindError 把 json 绑定错误兜底成 invalid_filter。
func normalizeBindError(err error) error {
	if se, ok := err.(*SearchError); ok {
		return se
	}
	return invalidFilter("invalid request body: %v", err)
}

// ---------------------------------------------------------------------------
// 请求级预算
// ---------------------------------------------------------------------------

func checkRequestSize(raw []byte) error {
	if len(raw) == 0 {
		return invalidFilter("empty request body")
	}
	if len(raw) > MaxSearchRequestBytes {
		return tooComplex("request body exceeds %d bytes", MaxSearchRequestBytes)
	}
	return nil
}

// filterBudget 记录一棵过滤树的节点数。
type filterBudget struct {
	nodes        int
	subtreeRoots int
}

func (b *filterBudget) addNode() error {
	b.nodes++
	if b.nodes > MaxFilterNodes {
		return tooComplex("filter nodes exceed %d", MaxFilterNodes)
	}
	return nil
}

func (b *filterBudget) addSubtreeRoots(n int) error {
	b.subtreeRoots += n
	if b.subtreeRoots > MaxSubtreeRoots {
		return tooComplex("subtree roots exceed %d", MaxSubtreeRoots)
	}
	return nil
}

// ---------------------------------------------------------------------------
// token 级严格扫描：保序、查重、拒 null（值树里用 nil 表示 JSON null）
// ---------------------------------------------------------------------------

// decodeStrictRaw 用 json.Decoder 的 token 流逐层读取，检测重复键。
// 任何语法错误都折成 invalid_filter。
func decodeStrictRaw(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := readStrictValue(dec, 0)
	if err != nil {
		return nil, err
	}
	// 不允许尾随内容。
	if _, err := dec.Token(); err != io.EOF {
		return nil, invalidFilter("unexpected trailing JSON content")
	}
	return val, nil
}

const maxRawDepth = 64 // 原始 JSON 的绝对深度上限（防病态嵌套）

func readStrictValue(dec *json.Decoder, depth int) (any, error) {
	if depth > maxRawDepth {
		return nil, invalidFilter("JSON nesting too deep")
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, invalidFilter("invalid JSON body: %v", err)
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			return readStrictObject(dec, depth)
		case '[':
			return readStrictArray(dec, depth)
		default:
			return nil, invalidFilter("unexpected JSON delimiter %q", t)
		}
	case json.Number:
		return t, nil
	case string:
		return t, nil
	case bool:
		return t, nil
	case nil:
		return nil, nil // JSON null
	default:
		return nil, invalidFilter("unexpected JSON token %T", tok)
	}
}

func readStrictObject(dec *json.Decoder, depth int) (any, error) {
	out := make(map[string]any)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, invalidFilter("invalid JSON object key: %v", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, invalidFilter("JSON object key must be a string")
		}
		if _, dup := out[key]; dup {
			return nil, invalidFilter("duplicate key %q", key)
		}
		val, err := readStrictValue(dec, depth+1)
		if err != nil {
			return nil, err
		}
		out[key] = val
	}
	// 消费 '}'。
	if _, err := dec.Token(); err != nil {
		return nil, invalidFilter("invalid JSON object: %v", err)
	}
	return out, nil
}

func readStrictArray(dec *json.Decoder, depth int) (any, error) {
	out := make([]any, 0)
	for dec.More() {
		val, err := readStrictValue(dec, depth+1)
		if err != nil {
			return nil, err
		}
		out = append(out, val)
	}
	if _, err := dec.Token(); err != nil {
		return nil, invalidFilter("invalid JSON array: %v", err)
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// 通用形状校验助手
// ---------------------------------------------------------------------------

// expectObject 断言值为 JSON 对象（是 map，且不是 nil）。
func expectObject(v any, what string) (map[string]any, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, invalidFilter("%s must be a JSON object", what)
	}
	return m, nil
}

// rejectUnknown 断言对象里没有 allowed 之外的键。
func rejectUnknown(m map[string]any, what string, allowed ...string) error {
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, a := range allowed {
		allowedSet[a] = struct{}{}
	}
	for k := range m {
		if _, ok := allowedSet[k]; !ok {
			return invalidFilter("unknown field %q in %s", k, what)
		}
	}
	return nil
}

// asNonEmptyStringArray 断言值为非空字符串数组（且元素非空串）。
func asNonEmptyStringArray(v any, what string) ([]string, error) {
	arr, ok := v.([]any)
	if !ok {
		return nil, invalidFilter("%s must be an array", what)
	}
	if len(arr) == 0 {
		return nil, invalidFilter("%s must not be empty", what)
	}
	out := make([]string, 0, len(arr))
	for i, item := range arr {
		s, ok := item.(string)
		if !ok {
			return nil, invalidFilter("%s[%d] must be a string", what, i)
		}
		if strings.TrimSpace(s) == "" {
			return nil, invalidFilter("%s[%d] must not be empty", what, i)
		}
		out = append(out, s)
	}
	return out, nil
}

// checkIDSetSize 断言 ID 集合元素数不超过 MaxIDSetSize。
func checkIDSetSize(items []string, what string) error {
	if len(items) > MaxIDSetSize {
		return tooComplex("%s exceeds %d items", what, MaxIDSetSize)
	}
	return nil
}

// ---------------------------------------------------------------------------
// 叶子校验
// ---------------------------------------------------------------------------

// validateInString 校验 InFilter[string] 形状（对象恰有 in 键）。
func validateInString(v any, what string, b *filterBudget) ([]string, error) {
	m, err := expectObject(v, what)
	if err != nil {
		return nil, err
	}
	if err := requireExactKeys(m, what, "in"); err != nil {
		return nil, err
	}
	items, err := asNonEmptyStringArray(m["in"], what+".in")
	if err != nil {
		return nil, err
	}
	if err := checkIDSetSize(items, what+".in"); err != nil {
		return nil, err
	}
	return items, nil
}

// validateEnumIn 校验枚举 InFilter：in 集合元素必须都在 allowed 中。
func validateEnumIn(v any, what string, allowed map[string]struct{}, b *filterBudget) error {
	items, err := validateInString(v, what, b)
	if err != nil {
		return err
	}
	for _, it := range items {
		if _, ok := allowed[it]; !ok {
			return invalidFilter("invalid enum value %q in %s", it, what)
		}
	}
	return nil
}

// validateNameFilter 校验 name 谓词：method + value。
func validateNameFilter(v any, what string) error {
	m, err := expectObject(v, what)
	if err != nil {
		return err
	}
	if err := requireExactKeys(m, what, "method", "value"); err != nil {
		return err
	}
	method, ok := m["method"].(string)
	if !ok {
		return invalidFilter("%s.method must be a string", what)
	}
	switch NameMatchMethod(method) {
	case NameMatchExact, NameMatchPrefix, NameMatchContains:
	default:
		return invalidFilter("invalid name match method %q in %s", method, what)
	}
	val, ok := m["value"].(string)
	if !ok || strings.TrimSpace(val) == "" {
		return invalidFilter("%s.value must be a non-empty string", what)
	}
	return nil
}

// validateEqFilter 校验 eq 单值精确叶子。
func validateEqFilter(v any, what string) error {
	m, err := expectObject(v, what)
	if err != nil {
		return err
	}
	if err := requireExactKeys(m, what, "eq"); err != nil {
		return err
	}
	val, ok := m["eq"].(string)
	if !ok || strings.TrimSpace(val) == "" {
		return invalidFilter("%s.eq must be a non-empty string", what)
	}
	return nil
}

// validateMemberDepartmentFilter 校验成员搜索的 department 谓词。
func validateMemberDepartmentFilter(v any, what string, b *filterBudget) error {
	m, err := expectObject(v, what)
	if err != nil {
		return err
	}
	if err := rejectUnknown(m, what, "departmentIDs", "scope", "relationTypes"); err != nil {
		return err
	}
	idsRaw, ok := m["departmentIDs"]
	if !ok {
		return invalidFilter("%s.departmentIDs is required", what)
	}
	ids, err := asNonEmptyStringArray(idsRaw, what+".departmentIDs")
	if err != nil {
		return err
	}
	if err := checkIDSetSize(ids, what+".departmentIDs"); err != nil {
		return err
	}
	if err := b.addSubtreeRoots(len(ids)); err != nil {
		return err
	}
	if sc, ok := m["scope"]; ok {
		s, ok := sc.(string)
		if !ok {
			return invalidFilter("%s.scope must be a string", what)
		}
		switch DepartmentScope(s) {
		case DepartmentScopeDirect, DepartmentScopeSubtree:
		default:
			return invalidFilter("invalid department scope %q", s)
		}
	}
	if rt, ok := m["relationTypes"]; ok {
		if err := validateEnumArray(rt, what+".relationTypes", departmentRelationValues()); err != nil {
			return err
		}
	}
	return nil
}

// validateMemberRoleFilter 校验成员搜索的 role 谓词：roleIDs 与 appID(+codes) 互斥。
func validateMemberRoleFilter(v any, what string, b *filterBudget) error {
	m, err := expectObject(v, what)
	if err != nil {
		return err
	}
	if err := rejectUnknown(m, what, "roleIDs", "appID", "codes"); err != nil {
		return err
	}
	_, hasRoleIDs := m["roleIDs"]
	appIDRaw, hasAppID := m["appID"]
	codesRaw, hasCodes := m["codes"]
	if hasCodes && !hasAppID {
		return invalidFilter("%s.codes requires appID", what)
	}
	if hasRoleIDs && (hasAppID || hasCodes) {
		return invalidFilter("%s.roleIDs and appID are mutually exclusive", what)
	}
	if !hasRoleIDs && !hasAppID {
		return invalidFilter("%s requires roleIDs or appID", what)
	}
	if hasRoleIDs {
		ids, err := asNonEmptyStringArray(m["roleIDs"], what+".roleIDs")
		if err != nil {
			return err
		}
		if err := checkIDSetSize(ids, what+".roleIDs"); err != nil {
			return err
		}
		return nil
	}
	appID, ok := appIDRaw.(string)
	if !ok || strings.TrimSpace(appID) == "" {
		return invalidFilter("%s.appID must be a non-empty string", what)
	}
	if hasCodes {
		codes, err := asNonEmptyStringArray(codesRaw, what+".codes")
		if err != nil {
			return err
		}
		if err := checkIDSetSize(codes, what+".codes"); err != nil {
			return err
		}
	}
	return nil
}

// requireExactKeys 断言对象恰好有给定的键集合（无缺失、无多余）。
func requireExactKeys(m map[string]any, what string, keys ...string) error {
	if len(m) != len(keys) {
		return invalidFilter("%s must contain exactly %v", what, keys)
	}
	for _, k := range keys {
		if _, ok := m[k]; !ok {
			return invalidFilter("%s missing key %q", what, k)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// 各资源过滤节点校验
// ---------------------------------------------------------------------------

// validateGroupAndNot 处理 and/or/not 三个复合键。返回 handled=false 表示不是复合键。
func validateGroupAndNot(key string, inner any, depth int, b *filterBudget, recurse func(any, int, *filterBudget) error) (bool, error) {
	switch key {
	case "and", "or":
		arr, ok := inner.([]any)
		if !ok {
			return true, invalidFilter("%s must be an array of filter nodes", key)
		}
		if len(arr) < 2 {
			return true, invalidFilter("%s needs at least two child nodes", key)
		}
		if len(arr) > MaxGroupChildren {
			return true, tooComplex("%s exceeds %d children", key, MaxGroupChildren)
		}
		for _, child := range arr {
			if err := recurse(child, depth+1, b); err != nil {
				return true, err
			}
		}
		return true, nil
	case "not":
		if _, ok := inner.(map[string]any); !ok {
			return true, invalidFilter("not must be a filter node object")
		}
		if err := recurse(inner, depth+1, b); err != nil {
			return true, err
		}
		return true, nil
	}
	return false, nil
}

// singleField 取节点唯一键。
func singleField(m map[string]any, what string) (string, any, error) {
	if len(m) == 0 {
		return "", nil, invalidFilter("%s must not be an empty node", what)
	}
	if len(m) != 1 {
		return "", nil, invalidFilter("%s must have exactly one field (got %d)", what, len(m))
	}
	for k, v := range m {
		if v == nil {
			return "", nil, invalidFilter("%s.%s must not be null", what, k)
		}
		return k, v, nil
	}
	return "", nil, invalidFilter("%s must have exactly one field", what)
}

func validateMemberNode(v any, depth int, b *filterBudget) error {
	if depth > MaxFilterDepth {
		return tooComplex("filter depth exceeds %d", MaxFilterDepth)
	}
	if err := b.addNode(); err != nil {
		return err
	}
	m, err := expectObject(v, "filter node")
	if err != nil {
		return err
	}
	key, inner, err := singleField(m, "filter node")
	if err != nil {
		return err
	}
	if handled, err := validateGroupAndNot(key, inner, depth, b, validateMemberNode); handled {
		return err
	}
	switch key {
	case "userID":
		_, err = validateInString(inner, "userID", b)
		return err
	case "name":
		return validateNameFilter(inner, "name")
	case "status":
		return validateEnumIn(inner, "status", memberStatusValues(), b)
	case "userType":
		return validateEnumIn(inner, "userType", memberUserTypeValues(), b)
	case "email":
		return validateEqFilter(inner, "email")
	case "phone":
		return validateEqFilter(inner, "phone")
	case "department":
		return validateMemberDepartmentFilter(inner, "department", b)
	case "role":
		return validateMemberRoleFilter(inner, "role", b)
	default:
		return invalidFilter("unknown member filter field %q", key)
	}
}

func validateDepartmentNode(v any, depth int, b *filterBudget) error {
	if depth > MaxFilterDepth {
		return tooComplex("filter depth exceeds %d", MaxFilterDepth)
	}
	if err := b.addNode(); err != nil {
		return err
	}
	m, err := expectObject(v, "filter node")
	if err != nil {
		return err
	}
	key, inner, err := singleField(m, "filter node")
	if err != nil {
		return err
	}
	if handled, err := validateGroupAndNot(key, inner, depth, b, validateDepartmentNode); handled {
		return err
	}
	switch key {
	case "departmentID":
		_, err = validateInString(inner, "departmentID", b)
		return err
	case "parentID":
		_, err = validateInString(inner, "parentID", b)
		return err
	case "subtreeOf":
		items, e := validateInString(inner, "subtreeOf", b)
		if e != nil {
			return e
		}
		return b.addSubtreeRoots(len(items))
	case "name":
		return validateNameFilter(inner, "name")
	default:
		return invalidFilter("unknown department filter field %q", key)
	}
}

func validateRoleNode(v any, depth int, b *filterBudget) error {
	if depth > MaxFilterDepth {
		return tooComplex("filter depth exceeds %d", MaxFilterDepth)
	}
	if err := b.addNode(); err != nil {
		return err
	}
	m, err := expectObject(v, "filter node")
	if err != nil {
		return err
	}
	key, inner, err := singleField(m, "filter node")
	if err != nil {
		return err
	}
	if handled, err := validateGroupAndNot(key, inner, depth, b, validateRoleNode); handled {
		return err
	}
	switch key {
	case "roleID":
		_, err = validateInString(inner, "roleID", b)
		return err
	case "appID":
		_, err = validateInString(inner, "appID", b)
		return err
	case "code":
		_, err = validateInString(inner, "code", b)
		return err
	case "name":
		return validateNameFilter(inner, "name")
	default:
		return invalidFilter("unknown role filter field %q", key)
	}
}

func validateDepartmentMembershipNode(v any, depth int, b *filterBudget) error {
	if depth > MaxFilterDepth {
		return tooComplex("filter depth exceeds %d", MaxFilterDepth)
	}
	if err := b.addNode(); err != nil {
		return err
	}
	m, err := expectObject(v, "filter node")
	if err != nil {
		return err
	}
	key, inner, err := singleField(m, "filter node")
	if err != nil {
		return err
	}
	if handled, err := validateGroupAndNot(key, inner, depth, b, validateDepartmentMembershipNode); handled {
		return err
	}
	switch key {
	case "userID":
		_, err = validateInString(inner, "userID", b)
		return err
	case "departmentID":
		_, err = validateInString(inner, "departmentID", b)
		return err
	case "subtreeOf":
		items, e := validateInString(inner, "subtreeOf", b)
		if e != nil {
			return e
		}
		return b.addSubtreeRoots(len(items))
	case "relationType":
		return validateEnumIn(inner, "relationType", departmentRelationValues(), b)
	default:
		return invalidFilter("unknown department-membership filter field %q", key)
	}
}

func validateRoleAssignmentNode(v any, depth int, b *filterBudget) error {
	if depth > MaxFilterDepth {
		return tooComplex("filter depth exceeds %d", MaxFilterDepth)
	}
	if err := b.addNode(); err != nil {
		return err
	}
	m, err := expectObject(v, "filter node")
	if err != nil {
		return err
	}
	key, inner, err := singleField(m, "filter node")
	if err != nil {
		return err
	}
	if handled, err := validateGroupAndNot(key, inner, depth, b, validateRoleAssignmentNode); handled {
		return err
	}
	switch key {
	case "userID":
		_, err = validateInString(inner, "userID", b)
		return err
	case "roleID":
		_, err = validateInString(inner, "roleID", b)
		return err
	case "appID":
		_, err = validateInString(inner, "appID", b)
		return err
	default:
		return invalidFilter("unknown role-assignment filter field %q", key)
	}
}

// ---------------------------------------------------------------------------
// expand / sort / page 校验
// ---------------------------------------------------------------------------

func validateEnumArray(v any, what string, allowed map[string]struct{}) error {
	arr, ok := v.([]any)
	if !ok {
		return invalidFilter("%s must be an array", what)
	}
	if len(arr) == 0 {
		return invalidFilter("%s must not be empty", what)
	}
	seen := make(map[string]struct{}, len(arr))
	for i, item := range arr {
		s, ok := item.(string)
		if !ok {
			return invalidFilter("%s[%d] must be a string", what, i)
		}
		if _, ok := allowed[s]; !ok {
			return invalidFilter("invalid %s value %q", what, s)
		}
		if _, dup := seen[s]; dup {
			return invalidFilter("duplicate %s value %q", what, s)
		}
		seen[s] = struct{}{}
	}
	return nil
}

func validateSort(v any, what string, allowed map[string]struct{}) error {
	arr, ok := v.([]any)
	if !ok {
		return invalidFilter("%s must be an array", what)
	}
	if len(arr) == 0 {
		return invalidFilter("%s must not be empty", what)
	}
	for i, item := range arr {
		obj, err := expectObject(item, fmt.Sprintf("%s[%d]", what, i))
		if err != nil {
			return err
		}
		if err := rejectUnknown(obj, fmt.Sprintf("%s[%d]", what, i), "field", "direction"); err != nil {
			return err
		}
		f, ok := obj["field"].(string)
		if !ok {
			return invalidFilter("%s[%d].field must be a string", what, i)
		}
		if _, ok := allowed[f]; !ok {
			return invalidFilter("invalid sort field %q", f)
		}
		if d, ok := obj["direction"]; ok {
			ds, ok := d.(string)
			if !ok {
				return invalidFilter("%s[%d].direction must be a string", what, i)
			}
			switch SortDirection(ds) {
			case SortDirectionAsc, SortDirectionDesc:
			default:
				return invalidFilter("invalid sort direction %q", ds)
			}
		}
	}
	return nil
}

func validatePage(v any) error {
	m, err := expectObject(v, "page")
	if err != nil {
		return err
	}
	if err := rejectUnknown(m, "page", "limit", "cursor"); err != nil {
		return err
	}
	if lim, ok := m["limit"]; ok {
		num, ok := lim.(json.Number)
		if !ok {
			return invalidFilter("page.limit must be a number")
		}
		n, err := num.Int64()
		if err != nil {
			return invalidFilter("page.limit must be an integer")
		}
		if n < 1 {
			return invalidFilter("page.limit must be >= 1")
		}
		if n > MaxPageLimit {
			return invalidFilter("page.limit must be <= %d", MaxPageLimit)
		}
	}
	if cur, ok := m["cursor"]; ok {
		s, ok := cur.(string)
		if !ok {
			return invalidFilter("page.cursor must be a string")
		}
		if strings.TrimSpace(s) == "" {
			return invalidFilter("page.cursor must not be empty")
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// 枚举白名单
// ---------------------------------------------------------------------------

func memberStatusValues() map[string]struct{} {
	return map[string]struct{}{string(MemberStatusActive): {}, string(MemberStatusSuspended): {}}
}

func memberUserTypeValues() map[string]struct{} {
	return map[string]struct{}{string(MemberUserTypeMember): {}, string(MemberUserTypeMachine): {}}
}

func departmentRelationValues() map[string]struct{} {
	return map[string]struct{}{
		string(DepartmentRelationPrimary):   {},
		string(DepartmentRelationSecondary): {},
		string(DepartmentRelationLeader):    {},
	}
}

func memberExpandValues() map[string]struct{} {
	return map[string]struct{}{string(MemberExpandDepartments): {}, string(MemberExpandRoles): {}}
}

func departmentExpandValues() map[string]struct{} {
	return map[string]struct{}{string(DepartmentExpandParent): {}}
}

func departmentMembershipExpandValues() map[string]struct{} {
	return map[string]struct{}{
		string(DepartmentMembershipExpandMember):     {},
		string(DepartmentMembershipExpandDepartment): {},
	}
}

func roleAssignmentExpandValues() map[string]struct{} {
	return map[string]struct{}{string(RoleAssignmentExpandMember): {}, string(RoleAssignmentExpandRole): {}}
}

func memberSortFields() map[string]struct{} {
	return map[string]struct{}{string(MemberSortFieldID): {}, string(MemberSortFieldName): {}}
}

// defaultSortFields 是非成员资源的排序字段白名单：只允许根主键（id）。
func defaultSortFields() map[string]struct{} {
	return map[string]struct{}{"id": {}}
}

// ---------------------------------------------------------------------------
// 强类型绑定
// ---------------------------------------------------------------------------

func unmarshalStrict(raw []byte, out any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(out); err != nil {
		return err
	}
	return nil
}
