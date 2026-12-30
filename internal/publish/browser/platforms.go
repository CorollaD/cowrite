package browser

// Form is a kind of thing that can be published on a platform.
type Form string

const (
	// Note is pictures with a short text beside them.
	Note Form = "note"
	// Article is a long text with pictures in it.
	Article Form = "article"
)

// Limits are what a platform takes; zero where it states none.
type Limits struct {
	Title   int  `json:"title"`
	Text    int  `json:"text"`
	Images  int  `json:"images"`
	Summary int  `json:"summary"`
	Cover   bool `json:"cover"` // must have one
}

// Platform is a target reached this way.
type Platform struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Forms map[Form]Limits `json:"forms"`

	pages map[Form]page
	// Said on the page when nobody is signed in. Douyin shows this in place
	// of the editor, at the same address.
	login []string
}

// page is where a form is and what is on it.
type page struct {
	url   string
	enter string // to click if the form is not there yet
	title string
	body  string

	summary string
	cover   string // says so on the button that takes a cover

	pictures string // one element to each picture of a note

	minImage int  // pixels on the shorter side
	plain    bool // takes no tables, and marks links as a fault
}

// These follow the pages as they were on 2026-12-30.
const editor = `.tiptap.ProseMirror[contenteditable="true"]`

// Platforms are in display order.
var Platforms = []Platform{
	{
		ID: "xiaohongshu", Name: "小红书",
		Forms: map[Form]Limits{
			Note:    {Title: 20, Text: 1000, Images: 18},
			Article: {Title: 64},
		},
		login: []string{"短信登录", "扫码登录"},
		pages: map[Form]page{
			Note: {
				url:      "https://creator.xiaohongshu.com/publish/publish?from=homepage&target=image",
				enter:    "上传图文",
				title:    `input[placeholder*="标题"]`,
				body:     editor + `, div[role="textbox"][contenteditable="true"], .ql-editor`,
				pictures: ".img-preview-area .pr",
			},
			Article: {
				url:   "https://creator.xiaohongshu.com/publish/publish?from=homepage&target=article",
				enter: "开始写作",
				title: `textarea[placeholder*="输入标题"]`,
				body:  editor,
			},
		},
	},
	{
		ID: "douyin", Name: "抖音",
		Forms: map[Form]Limits{
			Note:    {Title: 20, Text: 1000, Images: 35},
			Article: {Title: 30, Text: 20000, Images: 30, Summary: 30, Cover: true},
		},
		login: []string{"扫码登录", "验证码登录"},
		pages: map[Form]page{
			Note: {
				url:   "https://creator.douyin.com/creator-micro/content/upload?default-tab=3",
				enter: "发布图文",
				title: `input[placeholder*="作品标题"]`,
				body:  `div.zone-container[contenteditable="true"], div[contenteditable="true"]`,
			},
			Article: {
				url:      "https://creator.douyin.com/creator-micro/content/post/article?enter_from=publish_page&media_type=article&type=new",
				title:    `input[placeholder*="文章标题"]`,
				body:     editor,
				summary:  `input[placeholder*="内容摘要"]`,
				cover:    "点击上传封面图",
				minImage: 100,
				plain:    true,
			},
		},
	},
}

// Find returns the platform with an id.
func Find(id string) (Platform, bool) {
	for _, p := range Platforms {
		if p.ID == id {
			return p, true
		}
	}
	return Platform{}, false
}

// Plain reports whether the editor of a form takes no tables or links.
func (p Platform) Plain(form Form) bool { return p.pages[form].plain }
