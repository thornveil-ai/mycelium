// Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC. All rights reserved.
// SPDX-License-Identifier: LicenseRef-Proprietary

package files

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/ledongthuc/pdf"
)

// =============================================================================
// TEXT EXTRACTION FROM BINARY FILE FORMATS
// =============================================================================

// extractor is a function that extracts plain text from a file on disk.
type extractor func(diskPath string) (string, error)

// extractors maps MIME types to their text extraction functions.
var extractors = map[string]extractor{
	"application/pdf": extractPDF,
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   extractDOCX,
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": extractPPTX,
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         extractXLSX,
}

// HasExtractor returns true if text extraction is available for the given MIME type.
func HasExtractor(mimeType string) bool {
	_, ok := extractors[mimeType]
	return ok
}

// ExtractText extracts plain text from a file at diskPath based on its MIME type.
// Returns an error if no extractor is available or if extraction fails.
func ExtractText(diskPath, mimeType string) (string, error) {
	fn, ok := extractors[mimeType]
	if !ok {
		return "", fmt.Errorf("no extractor for MIME type %s", mimeType)
	}
	return fn(diskPath)
}

// =============================================================================
// PDF EXTRACTION
// =============================================================================

func extractPDF(diskPath string) (string, error) {
	f, r, err := pdf.Open(diskPath)
	if err != nil {
		return "", fmt.Errorf("open PDF: %w", err)
	}
	defer f.Close()

	var sb strings.Builder
	numPages := r.NumPage()
	for i := 1; i <= numPages; i++ {
		page := r.Page(i)
		if page.V.IsNull() {
			continue
		}
		text, err := page.GetPlainText(nil)
		if err != nil {
			continue // skip unreadable pages
		}
		if numPages > 1 {
			fmt.Fprintf(&sb, "--- Page %d ---\n", i)
		}
		sb.WriteString(text)
		if i < numPages {
			sb.WriteString("\n")
		}
	}
	return sb.String(), nil
}

// =============================================================================
// DOCX EXTRACTION
// =============================================================================

func extractDOCX(diskPath string) (string, error) {
	zr, err := zip.OpenReader(diskPath)
	if err != nil {
		return "", fmt.Errorf("open DOCX: %w", err)
	}
	defer zr.Close()

	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			rc, err := f.Open()
			if err != nil {
				return "", fmt.Errorf("open document.xml: %w", err)
			}
			defer rc.Close()
			return extractDOCXDocument(rc)
		}
	}
	return "", fmt.Errorf("word/document.xml not found in DOCX")
}

// extractDOCXDocument parses Word XML tracking paragraphs for proper line breaks.
func extractDOCXDocument(r io.Reader) (string, error) {
	decoder := xml.NewDecoder(r)
	var sb strings.Builder
	inParagraph := false

	for {
		tok, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return sb.String(), nil // return what we have
		}

		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "p":
				if sb.Len() > 0 && inParagraph {
					sb.WriteString("\n")
				}
				inParagraph = true
			case "br":
				sb.WriteString("\n")
			case "tab":
				sb.WriteString("\t")
			}
		case xml.CharData:
			sb.Write(t)
		}
	}
	return sb.String(), nil
}

// =============================================================================
// PPTX EXTRACTION
// =============================================================================

var slideNameRe = regexp.MustCompile(`^ppt/slides/slide(\d+)\.xml$`)

func extractPPTX(diskPath string) (string, error) {
	zr, err := zip.OpenReader(diskPath)
	if err != nil {
		return "", fmt.Errorf("open PPTX: %w", err)
	}
	defer zr.Close()

	// Collect slide files and sort by number.
	type slideFile struct {
		num  int
		file *zip.File
	}
	var slides []slideFile

	for _, f := range zr.File {
		m := slideNameRe.FindStringSubmatch(f.Name)
		if m != nil {
			n, _ := strconv.Atoi(m[1])
			slides = append(slides, slideFile{num: n, file: f})
		}
	}
	sort.Slice(slides, func(i, j int) bool { return slides[i].num < slides[j].num })

	var sb strings.Builder
	for _, s := range slides {
		rc, err := s.file.Open()
		if err != nil {
			continue
		}
		text, err := extractXMLText(rc, "t")
		rc.Close()
		if err != nil || strings.TrimSpace(text) == "" {
			continue
		}
		fmt.Fprintf(&sb, "--- Slide %d ---\n%s\n\n", s.num, strings.TrimSpace(text))
	}
	return sb.String(), nil
}

// =============================================================================
// XLSX EXTRACTION
// =============================================================================

func extractXLSX(diskPath string) (string, error) {
	zr, err := zip.OpenReader(diskPath)
	if err != nil {
		return "", fmt.Errorf("open XLSX: %w", err)
	}
	defer zr.Close()

	// First read shared strings (most cell values reference these).
	sharedStrings := readSharedStrings(zr)

	// Then read sheet data.
	for _, f := range zr.File {
		if f.Name == "xl/worksheets/sheet1.xml" {
			rc, err := f.Open()
			if err != nil {
				continue
			}
			text, err := extractSheetData(rc, sharedStrings)
			rc.Close()
			if err == nil && text != "" {
				return text, nil
			}
		}
	}

	// Fallback: extract all <t> elements from shared strings.
	if len(sharedStrings) > 0 {
		return strings.Join(sharedStrings, "\n"), nil
	}
	return "", fmt.Errorf("no readable content in XLSX")
}

// readSharedStrings extracts the shared string table from an XLSX file.
func readSharedStrings(zr *zip.ReadCloser) []string {
	for _, f := range zr.File {
		if f.Name == "xl/sharedStrings.xml" {
			rc, err := f.Open()
			if err != nil {
				return nil
			}
			defer rc.Close()

			var strings []string
			decoder := xml.NewDecoder(rc)
			var current string
			inSI := false

			for {
				tok, err := decoder.Token()
				if err != nil {
					break
				}
				switch t := tok.(type) {
				case xml.StartElement:
					if t.Name.Local == "si" {
						inSI = true
						current = ""
					}
				case xml.EndElement:
					if t.Name.Local == "si" && inSI {
						strings = append(strings, current)
						inSI = false
					}
				case xml.CharData:
					if inSI {
						current += string(t)
					}
				}
			}
			return strings
		}
	}
	return nil
}

// extractSheetData reads cell values from a worksheet, resolving shared string references
// and inline string values (t="inlineStr" with <is><t> elements).
func extractSheetData(r io.Reader, sharedStrings []string) (string, error) {
	decoder := xml.NewDecoder(r)
	var sb strings.Builder
	var cellType string
	inValue := false
	inInlineStr := false
	inRow := false
	cellCount := 0

	for {
		tok, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return sb.String(), nil
		}

		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				if inRow && cellCount > 0 {
					sb.WriteString("\n")
				}
				inRow = true
				cellCount = 0
			case "c":
				cellType = ""
				for _, a := range t.Attr {
					if a.Name.Local == "t" {
						cellType = a.Value
					}
				}
			case "v":
				inValue = true
			case "is":
				// Inline string container (used when t="inlineStr").
				if cellType == "inlineStr" {
					inInlineStr = true
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inValue = false
			case "is":
				inInlineStr = false
			}
		case xml.CharData:
			if inValue {
				val := string(t)
				if cellType == "s" {
					// Shared string reference.
					idx, err := strconv.Atoi(strings.TrimSpace(val))
					if err == nil && idx >= 0 && idx < len(sharedStrings) {
						val = sharedStrings[idx]
					}
				}
				if cellCount > 0 {
					sb.WriteString("\t")
				}
				sb.WriteString(val)
				cellCount++
			} else if inInlineStr {
				// Inline string text from <is><t>...</t></is>.
				val := string(t)
				if val != "" {
					if cellCount > 0 {
						sb.WriteString("\t")
					}
					sb.WriteString(val)
					cellCount++
				}
			}
		}
	}
	if cellCount > 0 {
		sb.WriteString("\n")
	}
	return sb.String(), nil
}

// =============================================================================
// SHARED HELPERS
// =============================================================================

// extractXMLText extracts all text content from elements matching the given local name.
func extractXMLText(r io.Reader, localName string) (string, error) {
	decoder := xml.NewDecoder(r)
	var sb strings.Builder
	capture := false

	for {
		tok, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return sb.String(), nil
		}

		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == localName {
				capture = true
			}
		case xml.EndElement:
			if t.Name.Local == localName {
				capture = false
				sb.WriteString(" ")
			}
		case xml.CharData:
			if capture {
				sb.Write(t)
			}
		}
	}
	return sb.String(), nil
}
