package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var fileTypeNames = map[int]string{
	1: "期末",
	2: "期中",
	3: "补考",
	4: "资料",
	5: "其他学校",
	6: "神秘文件",
	7: "电子书",
}

var resourceIDPattern = regexp.MustCompile(`^file-([1-9][0-9]{0,18})$`)
var bareResourceIDPattern = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)

// Resource is the portion of a catalogue row safe and useful for an agent:
// stable identifier, discovery metadata, never the storage URL or account data.
type Resource struct {
	ResourceID   string `json:"resourceId"`
	Kind         string `json:"kind"`
	Title        string `json:"title"`
	Subject      string `json:"subject,omitempty"`
	School       string `json:"school,omitempty"`
	Year         int    `json:"year,omitempty"`
	FileType     int    `json:"fileType,omitempty"`
	FileTypeName string `json:"fileTypeName,omitempty"`
	Format       string `json:"format,omitempty"`
	Size         int64  `json:"size,omitempty"`
}

type rawFile struct {
	ID       flexInt64 `json:"fileId"`
	IDAlias  flexInt64 `json:"id"`
	FileName string    `json:"fileName"`
	Label    string    `json:"label"`
	Subject  string    `json:"fileSubject"`
	School   string    `json:"fileSchool"`
	Year     flexInt64 `json:"fileYear"`
	FileType flexInt64 `json:"fileType"`
	Size     flexInt64 `json:"fileSize"`
	Format   string    `json:"fileFormat"`
	Status   flexInt64 `json:"fileStatus"`
}

func resourceFromRaw(row rawFile) (Resource, bool) {
	id := int64(row.ID)
	if id <= 0 {
		id = int64(row.IDAlias)
	}
	title := strings.TrimSpace(row.FileName)
	if title == "" {
		title = strings.TrimSpace(row.Label)
	}
	if id <= 0 || title == "" {
		return Resource{}, false
	}
	fileType := int(row.FileType)
	resource := Resource{
		ResourceID:   fmt.Sprintf("file-%d", id),
		Kind:         "file",
		Title:        clipRunes(title, 240),
		Subject:      clipRunes(row.Subject, 120),
		School:       clipRunes(row.School, 120),
		Year:         int(row.Year),
		FileType:     fileType,
		FileTypeName: fileTypeNames[fileType],
		Format:       clipRunes(strings.ToLower(row.Format), 16),
		Size:         int64(row.Size),
	}
	return resource, true
}

func parseResourceID(value string) (int64, string, error) {
	value = strings.TrimSpace(value)
	if match := resourceIDPattern.FindStringSubmatch(value); match != nil {
		id, _ := strconv.ParseInt(match[1], 10, 64)
		return id, fmt.Sprintf("file-%d", id), nil
	}
	if bareResourceIDPattern.MatchString(value) {
		id, _ := strconv.ParseInt(value, 10, 64)
		return id, fmt.Sprintf("file-%d", id), nil
	}
	return 0, "", errf("INVALID_ARGUMENT", "资源 ID 必须形如 file-123。")
}

func resolveFileType(value string) (int, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, nil
	}
	if number, err := strconv.Atoi(value); err == nil {
		if _, ok := fileTypeNames[number]; ok {
			return number, nil
		}
		return 0, errf("INVALID_ARGUMENT", "资料类型只能是 1–7，或 期末/期中/补考/资料/其他学校/神秘文件/电子书。")
	}
	for number, name := range fileTypeNames {
		if value == name || value == name+"试卷" {
			return number, nil
		}
	}
	return 0, errf("INVALID_ARGUMENT", "资料类型只能是 1–7，或 期末/期中/补考/资料/其他学校/神秘文件/电子书。")
}

type searchQuery struct {
	Keyword  string `json:"keyword,omitempty"`
	Subject  string `json:"subject,omitempty"`
	School   string `json:"school,omitempty"`
	YearFrom int    `json:"yearFrom,omitempty"`
	YearTo   int    `json:"yearTo,omitempty"`
	FileType int    `json:"fileType,omitempty"`
	Page     int    `json:"page"`
	Limit    int    `json:"limit"`
}

type searchResult struct {
	OK        bool        `json:"ok"`
	Query     searchQuery `json:"query"`
	Total     int         `json:"total"`
	Items     []Resource  `json:"items"`
	HasMore   bool        `json:"hasMore"`
	Omitted   int         `json:"omitted"`
	Truncated bool        `json:"truncated,omitempty"`
}

func validateSearchQuery(q *searchQuery) error {
	q.Keyword = strings.TrimSpace(q.Keyword)
	q.Subject = strings.TrimSpace(q.Subject)
	q.School = strings.TrimSpace(q.School)
	for label, value := range map[string]*string{"关键词": &q.Keyword, "科目": &q.Subject, "学校": &q.School} {
		if len([]rune(*value)) > 120 {
			return errf("INVALID_ARGUMENT", label+"过长，最多 120 个字符。")
		}
	}
	if q.YearFrom != 0 && (q.YearFrom < 1900 || q.YearFrom > 2100) {
		return errf("INVALID_ARGUMENT", "起始年份必须在 1900–2100 之间。")
	}
	if q.YearTo != 0 && (q.YearTo < 1900 || q.YearTo > 2100) {
		return errf("INVALID_ARGUMENT", "结束年份必须在 1900–2100 之间。")
	}
	if q.YearFrom != 0 && q.YearTo != 0 && q.YearFrom > q.YearTo {
		return errf("INVALID_ARGUMENT", "起始年份不能晚于结束年份。")
	}
	if q.Page < 1 || q.Page > 10000 {
		return errf("INVALID_ARGUMENT", "页码必须在 1–10000 之间。")
	}
	if q.Limit < 1 || q.Limit > 50 {
		return errf("INVALID_ARGUMENT", "每页数量必须在 1–50 之间。")
	}
	if q.Keyword == "" && q.Subject == "" && q.School == "" && q.YearFrom == 0 && q.YearTo == 0 && q.FileType == 0 {
		return errf("INVALID_ARGUMENT", "至少提供一个检索条件：关键词、科目、学校、年份、类型。")
	}
	return nil
}

func (c *apiClient) search(ctx context.Context, q searchQuery) (searchResult, error) {
	values := url.Values{}
	if q.Keyword != "" {
		values.Set("keyword", q.Keyword)
	}
	if q.Subject != "" {
		values.Set("fileSubject", q.Subject)
	}
	if q.School != "" {
		values.Set("fileSchool", q.School)
	}
	if q.YearFrom != 0 {
		values.Set("yearFrom", strconv.Itoa(q.YearFrom))
	}
	if q.YearTo != 0 {
		values.Set("yearTo", strconv.Itoa(q.YearTo))
	}
	if q.FileType != 0 {
		values.Set("fileType", strconv.Itoa(q.FileType))
	}
	values.Set("pageNum", strconv.Itoa(q.Page))
	values.Set("pageSize", strconv.Itoa(q.Limit))
	raw, _, err := c.request(ctx, "GET", "datum/file/list", values, nil, false)
	if err != nil {
		return searchResult{}, err
	}
	var envelope struct {
		Code    *int              `json:"code"`
		Rows    []json.RawMessage `json:"rows"`
		Total   *flexInt64        `json:"total"`
		Message string            `json:"message"`
		Msg     string            `json:"msg"`
		Data    json.RawMessage   `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return searchResult{}, errf("UPSTREAM_INVALID", "PezMax 检索响应格式不正确。")
	}
	if envelope.Rows == nil && len(envelope.Data) > 0 {
		var nested struct {
			Rows  []json.RawMessage `json:"rows"`
			Total *flexInt64        `json:"total"`
		}
		if json.Unmarshal(envelope.Data, &nested) == nil {
			envelope.Rows = nested.Rows
			envelope.Total = nested.Total
		}
	}
	if envelope.Total == nil || *envelope.Total < 0 {
		return searchResult{}, errf("UPSTREAM_INVALID", "PezMax 检索响应缺少总数。")
	}
	items := make([]Resource, 0, len(envelope.Rows))
	for _, rawRow := range envelope.Rows {
		var row rawFile
		if err := json.Unmarshal(rawRow, &row); err != nil {
			continue
		}
		if item, ok := resourceFromRaw(row); ok {
			items = append(items, item)
		}
	}
	total := int(*envelope.Total)
	result := searchResult{
		OK:      true,
		Query:   q,
		Total:   total,
		Items:   items,
		Omitted: total - len(items),
	}
	if result.Omitted < 0 {
		result.Omitted = 0
	}
	result.HasMore = q.Page*q.Limit < total
	if q.Page > 1 && (q.Page-1)*q.Limit >= total {
		result.Truncated = true
	}
	return result, nil
}

func (c *apiClient) show(ctx context.Context, id int64, resourceID string) (Resource, error) {
	raw, _, err := c.request(ctx, "GET", fmt.Sprintf("datum/file/%d", id), nil, nil, false)
	if err != nil {
		return Resource{}, err
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return Resource{}, errf("UPSTREAM_INVALID", "PeZmax 资源响应格式不正确。")
	}
	data, err := marshalData(envelope.Data)
	if err != nil {
		return Resource{}, err
	}
	var row rawFile
	if json.Unmarshal(data, &row) != nil {
		return Resource{}, errf("UPSTREAM_INVALID", "PeZmax 资源字段格式不正确。")
	}
	resource, ok := resourceFromRaw(row)
	if !ok {
		return Resource{}, errf("NOT_FOUND", "未找到该资源。")
	}
	if resource.ResourceID != resourceID {
		return Resource{}, errf("UPSTREAM_INVALID", "PeZmax 返回了不匹配的资源。")
	}
	return resource, nil
}
