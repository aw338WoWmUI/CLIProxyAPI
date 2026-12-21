package helps

import (
	"strconv"
	"strings"

	"github.com/MoeForge/moego/ojson"
	log "github.com/sirupsen/logrus"
)

const (
	// codexInlineImageKeepRecent is how many large historical data-URL images
	// remain after the current user turn. Codex Desktop resends every prior
	// screenshot inline and without previous_response_id.
	codexInlineImageKeepRecent = 2
	// codexInlineImageOmitMinBytes is the data-URL length above which an
	// earlier image is replaced. HTTPS URLs and small data URLs stay.
	codexInlineImageOmitMinBytes = 8192

	codexOmittedInlineImageText = "[earlier inline image omitted]"
	codexOmittedInlineImagePart = `{"type":"input_text","text":"[earlier inline image omitted]"}`
	codexOmittedInlineImageItem = `{"type":"message","role":"user","content":[{"type":"input_text","text":"[earlier inline image omitted]"}]}`
)

type codexInlineImageHit struct {
	path      string
	size      int
	protected bool
	topLevel  bool
}

// CompactCodexInlineImagesDoc replaces older large data: input_image parts
// with a short text marker. Images in the latest user message stay, and the
// two newest earlier images stay. Image-generation requests are left alone.
// Call this before FinalizePayloadDoc so user payload rules remain last.
func CompactCodexInlineImagesDoc(doc *ojson.Doc) int {
	if doc == nil || doc.Len() == 0 {
		return 0
	}
	if doc.Get("tool_choice.type").String() == "image_generation" {
		return 0
	}

	// Read only leaf fields. After earlier edits split the document tree,
	// materializing an input item or content part reconstructs that subtree
	// and copies multi-megabyte inline images.
	lastUser := -1
	itemCount := 0
	for {
		itemPath := "input." + strconv.Itoa(itemCount)
		if !codexInlineInputItemExists(doc, itemPath) {
			break
		}
		kind := doc.Get(itemPath + ".type").String()
		if (kind == "" || kind == "message") && strings.EqualFold(doc.Get(itemPath+".role").String(), "user") {
			lastUser = itemCount
		}
		itemCount++
	}
	if itemCount == 0 {
		return 0
	}

	hits := make([]codexInlineImageHit, 0, 8)
	for index := 0; index < itemCount; index++ {
		itemPath := "input." + strconv.Itoa(index)
		protected := lastUser >= 0 && index == lastUser
		if doc.Get(itemPath+".type").String() == "input_image" {
			if size, ok := largeInlineImageSizeAt(doc, itemPath); ok {
				if lastUser >= 0 && index > lastUser {
					protected = true
				}
				hits = append(hits, codexInlineImageHit{path: itemPath, size: size, protected: protected, topLevel: true})
			}
			continue
		}
		collectCodexInlineImageParts(doc, itemPath, protected, &hits)
	}
	if len(hits) == 0 {
		return 0
	}

	omitUntil := 0
	historical := 0
	for _, hit := range hits {
		if !hit.protected {
			historical++
		}
	}
	if historical > codexInlineImageKeepRecent {
		omitUntil = historical - codexInlineImageKeepRecent
	}

	omitted := 0
	omittedBytes := 0
	seenHistorical := 0
	for _, hit := range hits {
		if hit.protected {
			continue
		}
		seenHistorical++
		if seenHistorical > omitUntil {
			continue
		}
		replacement := codexOmittedInlineImagePart
		if hit.topLevel {
			replacement = codexOmittedInlineImageItem
		}
		if errSet := doc.SetRaw(hit.path, replacement); errSet != nil {
			log.Errorf("codex: omit inline image at %s: %v", hit.path, errSet)
			continue
		}
		omitted++
		omittedBytes += hit.size
	}
	if omitted > 0 {
		log.Infof("codex: omitted %d earlier inline images (%d bytes)", omitted, omittedBytes)
	}
	return omitted
}

func collectCodexInlineImageParts(doc *ojson.Doc, itemPath string, protected bool, hits *[]codexInlineImageHit) {
	for _, field := range []string{"content", "output"} {
		for index := 0; ; index++ {
			path := itemPath + "." + field + "." + strconv.Itoa(index)
			if !doc.Get(path+".type").Exists() && !doc.Get(path+".text").Exists() && !codexInlineImageURLExists(doc, path) {
				break
			}
			if doc.Get(path+".type").String() != "input_image" {
				continue
			}
			size, ok := largeInlineImageSizeAt(doc, path)
			if !ok {
				continue
			}
			*hits = append(*hits, codexInlineImageHit{path: path, size: size, protected: protected})
		}
	}
}

func codexInlineInputItemExists(doc *ojson.Doc, itemPath string) bool {
	return doc.Get(itemPath+".type").Exists() ||
		doc.Get(itemPath+".role").Exists() ||
		doc.Get(itemPath+".id").Exists() ||
		doc.Get(itemPath+".content.0.type").Exists() ||
		doc.Get(itemPath+".output.0.type").Exists() ||
		codexInlineImageURLExists(doc, itemPath)
}

func codexInlineImageURLExists(doc *ojson.Doc, partPath string) bool {
	return doc.Get(partPath+".image_url.url").Exists() || doc.Get(partPath+".image_url").Type == ojson.String
}

func largeInlineImageSizeAt(doc *ojson.Doc, partPath string) (int, bool) {
	url := doc.Get(partPath + ".image_url.url")
	if url.Type != ojson.String {
		url = doc.Get(partPath + ".image_url")
		if url.Type != ojson.String {
			return 0, false
		}
	}
	value := url.Str
	if len(value) <= codexInlineImageOmitMinBytes || len(value) < 5 || !strings.EqualFold(value[:5], "data:") {
		return 0, false
	}
	return len(value), true
}
