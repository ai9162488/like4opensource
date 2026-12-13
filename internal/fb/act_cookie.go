package fb

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Cookie actions. Each function performs ONE attempt through the www
// GraphQL endpoint with the cookie and the fb_dtsg form token; retries are
// applied by runAction.

// GraphQL documents used with a cookie on www.
const (
	cookieFollowDoc = "6261418267245544" // CometUserFollowMutation
	cookieJoinDoc   = "6096541867139832" // GroupCometJoinForumMutation
	cookieReviewDoc = "7487132981401217" // ComposerStoryCreateMutation
)

// Sentinel bodies understood by Judge (whole-body rules).
const (
	sentinelBlocked  = "fb_blocked"
	sentinelLoggedIn = "cookie_not_login"
	// noticeMarker is the help-page id of the automation notice; Judge maps
	// a body containing it to Retry.
	noticeMarker = "601051028565049"
)

// Markers in www replies.
const (
	blockedHelpPath = "/help/contact/571927962827151"
	alreadyMember   = "unfollow_or_leave_group_menu_item_text"
)

var checkpointMarkers = []string{"828281030927956", "1501092823525282"}

var (
	reOwningProfile = regexp.MustCompile(`"owning_profile_id":"(\d+)"`)
	reDelegatePage  = regexp.MustCompile(`"subscribe_status":"[^"]*","delegate_page_id":"(\d+)"`)
	reGroupNodeID   = regexp.MustCompile(`"group":\{"id":"(\d+)"`)
	reIUser         = regexp.MustCompile(`(?:^|;)\s*i_user=(\d+)`)
)

// cookieActor is the id acting on Facebook: the page profile the cookie has
// switched to (i_user) when present, else the account (c_user).
func (s *Session) cookieActor() string {
	if m := reIUser.FindStringSubmatch(s.Cookie); m != nil {
		return m[1]
	}
	return s.UID
}

// wwwGraphQL posts a GraphQL document to www with the cookie.
func (s *Session) wwwGraphQL(ctx context.Context, dtsg, friendly, docID string, vars any) (reply, error) {
	actor := s.cookieActor()
	form := url.Values{
		"av":                       {actor},
		"__user":                   {actor},
		"__a":                      {"1"},
		"__comet_req":              {"15"},
		"fb_dtsg":                  {dtsg},
		"fb_api_caller_class":      {"RelayModern"},
		"fb_api_req_friendly_name": {friendly},
		"variables":                {mustJSON(vars)},
		"server_timestamps":        {"true"},
		"doc_id":                   {docID},
	}
	return s.send(ctx, http.MethodPost, s.Hosts.WWW+"/api/graphql/", form, http.Header{"X-Fb-Friendly-Name": {friendly}})
}

// cookieReplyVerdict maps www markers that Judge does not know to sentinel
// bodies: the "you are blocked" help link and checkpoint ids.
func cookieReplyVerdict(body string) (string, bool) {
	if strings.Contains(body, blockedHelpPath) {
		return sentinelBlocked, true
	}
	for _, m := range checkpointMarkers {
		if strings.Contains(body, m) {
			return sentinelLoggedIn, true
		}
	}
	return "", false
}

// openWWW loads a www page with the cookie. stop is non-nil when the page
// already decides the attempt: the automation notice, the login/checkpoint
// page, or a transport error.
func (s *Session) openWWW(ctx context.Context, path string) (rep reply, stop *attempt) {
	rep, err := s.send(ctx, http.MethodGet, s.Hosts.WWW+path, nil, htmlAccept)
	if err != nil {
		return rep, &attempt{err: err}
	}
	if rep.URL != nil && strings.Contains(rep.URL.String(), noticeMarker) {
		return rep, &attempt{body: noticeMarker}
	}
	if landedOnLogin(rep) {
		s.formToken = ""
		return rep, &attempt{body: sentinelLoggedIn}
	}
	return rep, nil
}

// formTokenFor returns the form token embedded in page, else the cached or
// freshly loaded one.
func (s *Session) formTokenFor(ctx context.Context, page string) (string, error) {
	if m := reFormInit.FindStringSubmatch(page); m != nil {
		return m[1], nil
	}
	return s.loadFormToken(ctx)
}

// subscribeCookie follows a profile or page. A non-numeric target (user
// name) is opened first to read its numeric id.
func (s *Session) subscribeCookie(ctx context.Context, id string) attempt {
	page := ""
	if !reDigitsOnly.MatchString(id) {
		rep, stop := s.openWWW(ctx, "/"+url.PathEscape(id))
		if stop != nil {
			return *stop
		}
		m := reOwningProfile.FindStringSubmatch(rep.Body)
		if m == nil {
			return finalAttempt(TargetGone, "profile id not found")
		}
		id, page = m[1], rep.Body
	}
	dtsg, err := s.formTokenFor(ctx, page)
	if err != nil {
		return attempt{err: err}
	}
	vars := map[string]any{
		"input": map[string]any{
			"attribution_id_v2":  attribution("ProfileCometTimelineListViewRoot.react,comet.profile.timeline.list"),
			"subscribe_location": "PROFILE",
			"subscribee_id":      id,
			"actor_id":           s.cookieActor(),
			"client_mutation_id": "1",
		},
		"scale": 1,
	}
	rep, err := s.wwwGraphQL(ctx, dtsg, "CometUserFollowMutation", cookieFollowDoc, vars)
	if err != nil {
		return attempt{err: err}
	}
	if body, ok := cookieReplyVerdict(rep.Body); ok {
		return attempt{body: body}
	}
	b := rep.Body
	if (strings.Contains(b, `subscribee":{"__typename":"User"`) && strings.Contains(b, "IS_SUBSCRIBED")) ||
		strings.Contains(b, `subscribee":{"__typename":"Page"`) {
		return attempt{done: true}
	}
	if strings.Contains(b, `"isNotCritical":1`) {
		return attempt{body: sentinelLoggedIn}
	}
	return attempt{body: b}
}

// bareFeedbackID returns the post part of an all-digit "owner_post" id:
// GraphQL (www and Graph host) only accepts the bare post id inside
// feedback ids and rejects composites (error 1675002).
func bareFeedbackID(id string) string {
	i := strings.LastIndex(id, "_")
	if i < 0 || i == len(id)-1 {
		return id
	}
	if !reDigitsOnly.MatchString(strings.ReplaceAll(id, "_", "")) {
		return id
	}
	return id[i+1:]
}

// reactCookie reacts through CometUFIFeedbackReactMutation.
func (s *Session) reactCookie(ctx context.Context, id, reaction string) attempt {
	postID := bareFeedbackID(id)
	if !reDigitsOnly.MatchString(postID) {
		return finalAttempt(Failed, "post id is not numeric")
	}
	dtsg, err := s.loadFormToken(ctx)
	if err != nil {
		return attempt{err: err}
	}
	reactionID := reactionIDs[reaction]
	vars := map[string]any{
		"input": map[string]any{
			"attribution_id_v2":     attribution("CometSinglePostRoot.react,comet.post.single"),
			"feedback_id":           encodeFeedbackID(postID),
			"feedback_reaction_id":  reactionID,
			"feedback_source":       "OBJECT",
			"is_tracking_encrypted": true,
			"tracking":              []any{},
			"session_id":            randomUUID(),
			"actor_id":              s.cookieActor(),
			"client_mutation_id":    "1",
		},
		"useDefaultActor": false,
		"scale":           1,
	}
	rep, err := s.wwwGraphQL(ctx, dtsg, "CometUFIFeedbackReactMutation", reactDoc, vars)
	if err != nil {
		return attempt{err: err}
	}
	if body, ok := cookieReplyVerdict(rep.Body); ok {
		return attempt{body: body}
	}
	var v struct {
		Data struct {
			FeedbackReact struct {
				Feedback struct {
					Info struct {
						ID string `json:"id"`
					} `json:"viewer_feedback_reaction_info"`
				} `json:"feedback"`
			} `json:"feedback_react"`
		} `json:"data"`
	}
	if firstJSON(rep.Body, &v) && v.Data.FeedbackReact.Feedback.Info.ID == reactionID {
		return attempt{done: true}
	}
	return attempt{body: rep.Body}
}

// joinGroupCookie asks to join a group via GroupCometJoinForumMutation.
func (s *Session) joinGroupCookie(ctx context.Context, gid string) attempt {
	rep, stop := s.openWWW(ctx, "/groups/"+url.PathEscape(gid)+"/about")
	if stop != nil {
		return *stop
	}
	if strings.Contains(rep.Body, alreadyMember) {
		return finalAttempt(Failed, "already a member")
	}
	if !reDigitsOnly.MatchString(gid) {
		m := reGroupNodeID.FindStringSubmatch(rep.Body)
		if m == nil {
			return finalAttempt(TargetGone, "group id not found")
		}
		gid = m[1]
	}
	dtsg, err := s.formTokenFor(ctx, rep.Body)
	if err != nil {
		return attempt{err: err}
	}
	actor := s.cookieActor()
	vars := map[string]any{
		"feedType":       "DISCUSSION",
		"groupID":        gid,
		"imageMediaType": "image/x-auto",
		"input": map[string]any{
			"action_source":     "GROUP_MALL",
			"attribution_id_v2": attribution("CometGroupDiscussionRoot.react,comet.group"),
			"group_id":          gid,
			"group_share_tracking_params": map[string]any{
				"app_id":        "2220391788200892",
				"exp_id":        "null",
				"is_from_share": false,
			},
			"actor_id":           actor,
			"client_mutation_id": "1",
		},
		"inviteShortLinkKey":           nil,
		"isChainingRecommendationUnit": false,
		"isEntityMenu":                 true,
		"scale":                        1,
		"source":                       "GROUP_MALL",
		"renderLocation":               "group_mall",
	}
	rep, err = s.wwwGraphQL(ctx, dtsg, "GroupCometJoinForumMutation", cookieJoinDoc, vars)
	if err != nil {
		return attempt{err: err}
	}
	if body, ok := cookieReplyVerdict(rep.Body); ok {
		return attempt{body: body}
	}
	var v struct {
		Data struct {
			Join struct {
				Group struct {
					Members struct {
						Count int `json:"count"`
					} `json:"group_member_profiles"`
				} `json:"group"`
			} `json:"group_request_to_join"`
		} `json:"data"`
	}
	if strings.Contains(rep.Body, "groups_tab") && firstJSON(rep.Body, &v) && v.Data.Join.Group.Members.Count > 0 {
		return attempt{done: true}
	}
	return attempt{body: rep.Body}
}

// recommendPageCookie posts a positive recommendation on a page through
// ComposerStoryCreateMutation.
func (s *Session) recommendPageCookie(ctx context.Context, pageID, text string) attempt {
	rep, stop := s.openWWW(ctx, "/"+url.PathEscape(pageID)+"/about")
	if stop != nil {
		stop.beforeWrite = true
		return *stop
	}
	if m := reDelegatePage.FindStringSubmatch(rep.Body); m != nil {
		pageID = m[1]
	} else if !reDigitsOnly.MatchString(pageID) {
		return finalAttempt(TargetGone, "page id not found")
	}
	dtsg, err := s.formTokenFor(ctx, rep.Body)
	if err != nil {
		return attempt{err: err, beforeWrite: true}
	}
	actor := s.cookieActor()
	session := randomUUID()
	vars := map[string]any{
		"input": map[string]any{
			"composer_entry_point":    "inline_composer",
			"composer_source_surface": "page_recommendation_tab",
			"idempotence_token":       session + "_FEED",
			"source":                  "WWW",
			"audience": map[string]any{
				"privacy": map[string]any{
					"allow":               []any{},
					"base_state":          "EVERYONE",
					"deny":                []any{},
					"tag_expansion_state": "UNSPECIFIED",
				},
			},
			"message":               map[string]any{"ranges": []any{}, "text": text},
			"with_tags_ids":         nil,
			"text_format_preset_id": "0",
			"page_recommendation":   map[string]any{"page_id": pageID, "rec_type": "POSITIVE"},
			"logging":               map[string]any{"composer_session_id": session},
			"navigation_data":       map[string]any{"attribution_id_v2": attribution("ProfileCometReviewsTabRoot.react,comet.profile.reviews")},
			"tracking":              []any{nil},
			"event_share_metadata":  map[string]any{"surface": "timeline"},
			"actor_id":              actor,
			"client_mutation_id":    "1",
		},
		"feedLocation":                        "PAGE_SURFACE_RECOMMENDATIONS",
		"feedbackSource":                      0,
		"focusCommentID":                      nil,
		"scale":                               1,
		"privacySelectorRenderLocation":       "COMET_STREAM",
		"renderLocation":                      "timeline",
		"useDefaultActor":                     false,
		"isTimeline":                          true,
		"isProfileReviews":                    true,
		"checkPhotosToReelsUpsellEligibility": false,
	}
	rep, err = s.wwwGraphQL(ctx, dtsg, "ComposerStoryCreateMutation", cookieReviewDoc, vars)
	if err != nil {
		return attempt{err: err}
	}
	if body, ok := cookieReplyVerdict(rep.Body); ok {
		return attempt{body: body}
	}
	var v struct {
		Data struct {
			StoryCreate struct {
				StoryID string `json:"story_id"`
			} `json:"story_create"`
		} `json:"data"`
	}
	if firstJSON(rep.Body, &v) && v.Data.StoryCreate.StoryID != "" {
		return attempt{done: true}
	}
	return attempt{body: rep.Body}
}
