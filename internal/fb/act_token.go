package fb

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Token actions. Each function performs ONE attempt; retries are applied by
// runAction. The token travels only in the "Authorization: OAuth" header
// that Session.send adds.

// reactionIDs maps a reaction kind to Facebook's GraphQL reaction id.
var reactionIDs = map[string]string{
	"like":  "1635855486666999",
	"love":  "1678524932434102",
	"care":  "613557422527858",
	"haha":  "115940658764963",
	"wow":   "478547315650144",
	"sad":   "908563459236466",
	"angry": "444813342392137",
}

// GraphQL documents used with a token on the Graph host.
const (
	tokenFollowDoc = "8959345304089984" // CometUserFollowMutation
	tokenJoinDoc   = "7644058935713191" // GroupCometJoinForumMutation
	reactDoc       = "6880473321999695" // ViewerReactionsMutation / CometUFIFeedbackReactMutation
)

// trustsGraphReply reports whether this token's Graph replies are final.
// Tokens of the Facebook Android/iOS apps (EAAAAU / EAAAAAY) get reliable
// Graph answers; other tokens (e.g. Business EAAG) fall back to GraphQL
// whenever the Graph call does not succeed.
func (s *Session) trustsGraphReply() bool {
	return strings.HasPrefix(s.Token, "EAAAAU") || strings.HasPrefix(s.Token, "EAAAAAY")
}

// encodeFeedbackID builds a GraphQL feedback id: base64("feedback:" + id).
func encodeFeedbackID(id string) string {
	return base64.StdEncoding.EncodeToString([]byte("feedback:" + id))
}

// graphOK reports a Graph write success: a bare `true` or {"success":true}.
func graphOK(body string) bool {
	body = strings.TrimSpace(body)
	if body == "true" {
		return true
	}
	var v struct {
		Success bool `json:"success"`
	}
	return json.Unmarshal([]byte(body), &v) == nil && v.Success
}

// graphErrorMessage returns error.message of a Graph error reply, or "".
func graphErrorMessage(body string) string {
	var v struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal([]byte(body), &v)
	return v.Error.Message
}

// hasIDField reports a Graph create success: the reply carries an "id"
// field (the rule the comment and share replies have always been judged by).
func hasIDField(body string) bool {
	return strings.Contains(body, `"id"`)
}

// graphPost sends a Graph write as POST with the parameters in the query.
func (s *Session) graphPost(ctx context.Context, base, path string, q url.Values) (reply, error) {
	u := base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return s.send(ctx, http.MethodPost, u, nil, nil)
}

// tokenGraphQL calls a GraphQL document on the Graph host with the token.
func (s *Session) tokenGraphQL(ctx context.Context, friendly, docID string, vars any) (reply, error) {
	q := url.Values{
		"doc_id":                   {docID},
		"method":                   {"post"},
		"locale":                   {"en_US"},
		"format":                   {"json"},
		"variables":                {mustJSON(vars)},
		"fb_api_req_friendly_name": {friendly},
		"fb_api_caller_class":      {"graphservice"},
		"server_timestamps":        {"true"},
	}
	return s.get(ctx, s.Hosts.Graph+"/graphql?"+q.Encode())
}

// attribution builds an attribution_id_v2 value for the given surface.
func attribution(surface string) string {
	return surface + ",via_cold_start," + strconv.FormatInt(time.Now().UnixMilli(), 10)
}

// subscribeToken: Graph POST /{id}/subscribers, then CometUserFollowMutation.
func (s *Session) subscribeToken(ctx context.Context, id string) attempt {
	rep, err := s.graphPost(ctx, s.Hosts.Graph, "/"+url.PathEscape(id)+"/subscribers", nil)
	if err != nil {
		return attempt{err: err}
	}
	if graphOK(rep.Body) {
		return attempt{done: true}
	}
	if s.trustsGraphReply() {
		return attempt{body: rep.Body}
	}
	vars := map[string]any{
		"input": map[string]any{
			"attribution_id_v2":     attribution("ProfileCometTimelineListViewRoot.react,comet.profile.timeline.list"),
			"is_tracking_encrypted": false,
			"subscribe_location":    "PROFILE",
			"subscribee_id":         id,
			"tracking":              nil,
			"actor_id":              s.UID,
			"client_mutation_id":    "1",
		},
		"scale": 1,
	}
	rep, err = s.tokenGraphQL(ctx, "CometUserFollowMutation", tokenFollowDoc, vars)
	if err != nil {
		return attempt{err: err}
	}
	var v struct {
		Data struct {
			ActorSubscribe struct {
				Subscribee struct {
					ID     string `json:"id"`
					Status string `json:"subscribe_status"`
				} `json:"subscribee"`
			} `json:"actor_subscribe"`
		} `json:"data"`
	}
	if firstJSON(rep.Body, &v) && (v.Data.ActorSubscribe.Subscribee.ID != "" || v.Data.ActorSubscribe.Subscribee.Status != "") {
		return attempt{done: true}
	}
	return attempt{body: rep.Body}
}

// isBarePostID reports an object id without the "owner_" prefix.
func isBarePostID(id string) bool {
	return !strings.Contains(id, "_")
}

// graphSaysGone reports the Graph "Object with ID ... does not exist" error
// (code 100, subcode 33 "Unsupported post request").
func graphSaysGone(body string) bool {
	return strings.Contains(graphErrorMessage(body), "does not exist")
}

// reactToken: Graph POST /{id}/reactions?type=, then ViewerReactionsMutation.
// Graph has no "care" type, so care goes straight to GraphQL.
//
// When Graph says a bare post id does not exist, the reply is returned
// before any GraphQL call: the caller resolves the "owner_post" id and
// reacts again (Perform), and GraphQL would only repeat the same feedback
// id afterwards.
func (s *Session) reactToken(ctx context.Context, id, reaction string) attempt {
	if reaction != "care" {
		q := url.Values{"type": {strings.ToUpper(reaction)}}
		path := "/" + url.PathEscape(id) + "/reactions"
		rep, err := s.graphPost(ctx, s.Hosts.Graph, path, q)
		if err != nil {
			return attempt{err: err}
		}
		// Comment reactions need an explicit newer API version.
		if !graphOK(rep.Body) && strings.Contains(graphErrorMessage(rep.Body), "Reacting to comments requires version v3.2 or higher") {
			rep, err = s.graphPost(ctx, s.Hosts.Graph, "/v3.2"+path, q)
			if err != nil {
				return attempt{err: err}
			}
		}
		if graphOK(rep.Body) {
			return attempt{done: true}
		}
		switch gone := graphSaysGone(rep.Body); {
		case gone && isBarePostID(id):
			return attempt{body: rep.Body}
		case gone:
			// A composite id Graph says is gone may still work through
			// GraphQL, for every token kind.
		case s.trustsGraphReply():
			// Everything else is final for these tokens.
			return attempt{body: rep.Body}
		}
	}
	return s.reactTokenGraphQL(ctx, id, reaction)
}

// reactTokenGraphQL reacts through ViewerReactionsMutation on the Graph host.
// The feedback id is always built from the bare post part of id.
func (s *Session) reactTokenGraphQL(ctx context.Context, id, reaction string) attempt {
	vars := map[string]any{
		"input": map[string]any{
			"attribution_id_v2":     attribution("FeedFiltersFragment,native_newsfeed"),
			"feedback_id":           encodeFeedbackID(bareFeedbackID(id)),
			"feedback_reaction_id":  reactionIDs[reaction],
			"feedback_source":       "native_newsfeed",
			"feedback_referrer":     "native_newsfeed",
			"is_tracking_encrypted": true,
			"tracking":              []string{""},
			"session_id":            randomUUID(),
			"actor_id":              s.UID,
			"client_mutation_id":    "2",
		},
		"useDefaultActor":  false,
		"scale":            1,
		"action_timestamp": time.Now().Unix(),
	}
	rep, err := s.tokenGraphQL(ctx, "ViewerReactionsMutation", reactDoc, vars)
	if err != nil {
		return attempt{err: err}
	}
	var v struct {
		Data struct {
			FeedbackReact struct {
				Feedback struct {
					CanViewerReact bool `json:"can_viewer_react"`
				} `json:"feedback"`
			} `json:"feedback_react"`
		} `json:"data"`
	}
	if firstJSON(rep.Body, &v) && v.Data.FeedbackReact.Feedback.CanViewerReact {
		return attempt{done: true}
	}
	return attempt{body: rep.Body}
}

// commentPassTexts are replies that still mean the comment was posted.
var commentPassTexts = []string{
	reduceDataText,
	"The active admin of the current profile is in a blocking checkpoint",
}

// commentToken: {GraphBeta}/{id}/comments?method=post&message=.
func (s *Session) commentToken(ctx context.Context, id, text string) attempt {
	q := url.Values{"method": {"post"}, "message": {text}}
	rep, err := s.get(ctx, s.Hosts.GraphBeta+"/"+url.PathEscape(id)+"/comments?"+q.Encode())
	if err != nil {
		return attempt{err: err}
	}
	if hasIDField(rep.Body) {
		return attempt{done: true}
	}
	for _, t := range commentPassTexts {
		if strings.Contains(rep.Body, t) {
			return attempt{done: true}
		}
	}
	return attempt{body: rep.Body}
}

// shareToken: {Graph}/me/feed?link=...&privacy=EVERYONE; pages may not set
// privacy, so that refusal is retried without it.
func (s *Session) shareToken(ctx context.Context, id string) attempt {
	link := id
	if !strings.HasPrefix(link, "http") {
		link = "https://www.facebook.com/" + id
	}
	q := url.Values{"link": {link}, "method": {"post"}, "privacy": {`{"value":"EVERYONE"}`}}
	var rep reply
	for i := 0; i < 2; i++ {
		var err error
		rep, err = s.get(ctx, s.Hosts.Graph+"/me/feed?"+q.Encode())
		if err != nil {
			return attempt{err: err}
		}
		if !strings.Contains(rep.Body, "Posts where the actor is a page cannot also include privacy") {
			break
		}
		q.Del("privacy")
	}
	if hasIDField(rep.Body) {
		return attempt{done: true}
	}
	return attempt{body: rep.Body}
}

// joinGroupToken: Graph POST /{gid}/members?member={uid}, then
// GroupCometJoinForumMutation.
func (s *Session) joinGroupToken(ctx context.Context, gid string) attempt {
	if s.UID == "" {
		return finalAttempt(Failed, "account id unknown")
	}
	q := url.Values{"member": {s.UID}}
	rep, err := s.graphPost(ctx, s.Hosts.Graph, "/"+url.PathEscape(gid)+"/members", q)
	if err != nil {
		return attempt{err: err}
	}
	if graphOK(rep.Body) {
		return attempt{done: true}
	}
	if s.trustsGraphReply() {
		return attempt{body: rep.Body}
	}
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
			"actor_id":           s.UID,
			"client_mutation_id": "5",
		},
		"inviteShortLinkKey":           nil,
		"isChainingRecommendationUnit": false,
		"scale":                        1,
		"source":                       "GROUP_MALL",
		"renderLocation":               "group_mall",
		"__relay_internal__pv__GroupsCometGroupChatLazyLoadLastMessageSnippetrelayprovider": false,
	}
	rep, err = s.tokenGraphQL(ctx, "GroupCometJoinForumMutation", tokenJoinDoc, vars)
	if err != nil {
		return attempt{err: err}
	}
	var v struct {
		Data struct {
			Join struct {
				Group struct {
					ID string `json:"id"`
				} `json:"group"`
			} `json:"group_request_to_join"`
		} `json:"data"`
	}
	if firstJSON(rep.Body, &v) && v.Data.Join.Group.ID != "" {
		return attempt{done: true}
	}
	return attempt{body: rep.Body}
}
