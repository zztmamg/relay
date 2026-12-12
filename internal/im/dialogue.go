package im

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"relay/internal/model"
)

// How a DingTalk conversation maps onto Relay.
//
// A private chat is one continuous conversation with the person's personal
// assistant. A project group is the project's shared entry: a message is a
// request to the project assistant, unless Relay just spoke to that person
// about a task, in which case the message continues that task (answers its
// open question, or follows up on it). "/new" drops that link.
//
// Relay does not confirm receipt. The assistant or task that handles the
// message answers; saying "received" first would be a second message that
// tells the person nothing.

const privateHelp = "这里是你的个人助手，直接说需要什么即可。\n/空间：查看或切换个人工作空间\n批准 / 拒绝：对刚收到的方案做决定\n进度 / 停止：查看或终止刚才提到的任务\n/new：结束对当前任务的跟进\n完整过程和历史在 Relay 网页查看。"
const groupHelp = "@我 并说明需求，项目助手会接手。\n我就某个任务回复你之后，你的下一条消息会继续这个任务（回答问题或补充要求）。\n批准 / 拒绝：对刚收到的方案做决定\n进度 / 停止：查看或终止这个任务\n/new：下一条消息作为新的请求\n完整过程和历史在 Relay 网页查看。"

// saTriggerKey mirrors the runtime's key('relay', project, inputId).
func saTriggerKey(project, input string) string {
	raw, _ := json.Marshal([]string{"relay", project, input})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:32]
}

// assistant sends a request to the personal assistant this private chat uses.
func (r *Router) assistant(ctx context.Context, actor model.Actor, c *conversation, method, suffix string, body any) (json.RawMessage, error) {
	if c.AssistantID != "" && r.Assistant != nil {
		return r.Assistant(ctx, actor, c.AssistantID, method, suffix, body)
	}
	return r.Superagent.Request(ctx, actor, method, "/v1/wss"+suffix, body)
}

func (r *Router) superagentConversation(ctx context.Context, actor model.Actor, c *conversation, message Message) (Response, error) {
	if r.Superagent == nil {
		return say("Relay 的任务服务还没有连接上，请稍后再试。"), nil
	}
	state, err := r.Snapshot(actor)
	if err != nil {
		return Response{}, err
	}
	actor = state.Actor
	if actor.ID == "" {
		return Response{}, errors.New("已关联的账号不可用")
	}
	c.SenderID = message.SenderID
	group := message.ConversationType == "2"
	if !group && c.SuperagentActor != actor.ID {
		// The private chat now belongs to another account: start clean.
		for key := range c.Watches {
			if strings.HasPrefix(key, "sa:") {
				delete(c.Watches, key)
			}
		}
		c.SuperagentActor, c.SuperagentInputs, c.InputActors, c.AssistantID = actor.ID, nil, nil, ""
		c.References = nil
		c.InputSenders = nil
		c.InputMessages = nil
		c.InputTexts = nil
		c.InputTickets = nil
		c.SuperagentTargets = nil
	}
	project := ""
	if group {
		if project = r.saGroupProject(*c, state); project == "" {
			return say("这个群还没有绑定项目，请由所有者在 Relay 网页绑定。"), nil
		}
	}
	c.ProjectID = project
	if c.SuperagentTargets == nil {
		c.SuperagentTargets = map[string]superagentTarget{}
	}
	topic := c.SuperagentTargets[actor.ID]
	if ref, ok := resolveReference(*c, message); ok {
		topic = ref.Target
		c.SuperagentTargets[actor.ID] = topic
	} else if message.QuotedText != "" || message.QuotedID != "" {
		if strings.TrimSpace(message.Text) == "批准" || strings.TrimSpace(message.Text) == "拒绝" {
			return say("无法确认引用的方案版本，请使用该方案的按钮或重新查看当前方案。"), nil
		}
		// An unrecognized quote must not silently inherit an unrelated latest task.
		topic = superagentTarget{}
	}
	if group && topic.ProjectID != project {
		delete(c.SuperagentTargets, actor.ID)
		topic = superagentTarget{}
	}
	text := strings.TrimSpace(message.Text)
	switch {
	case text == "":
		return say("请直接说明你需要什么。"), nil
	case text == "/help" || text == "帮助":
		if group {
			return say(groupHelp), nil
		}
		return say(privateHelp), nil
	case text == "/new" || text == "新话题":
		delete(c.SuperagentTargets, actor.ID)
		return say("好的，下一条消息会作为新的请求处理。"), nil
	case !group && (text == "/空间" || strings.HasPrefix(text, "/空间 ")):
		return r.switchWorkspace(ctx, actor, c, strings.TrimSpace(strings.TrimPrefix(text, "/空间")))
	case text == "批准" || text == "拒绝":
		return r.decideTopicPlan(ctx, actor, c, topic, text)
	case text == "进度" || text == "停止":
		if topic.TicketID == "" {
			return say("当前没有正在跟进的任务。我就某个任务回复你之后，才能用“进度”或“停止”。"), nil
		}
		if text == "停止" {
			_, err := r.Superagent.Request(ctx, actor, http.MethodPost, saBase(topic.ProjectID)+"/tasks/"+url.PathEscape(topic.TicketID)+"/stop", map[string]any{})
			return say("已请求终止这个任务。"), err
		}
		task, found, err := r.saTask(ctx, actor, topic.ProjectID, topic.TicketID)
		if err != nil {
			return Response{}, err
		}
		if !found {
			delete(c.SuperagentTargets, actor.ID)
			return say("这个任务已经不存在了。"), nil
		}
		return saTaskResponse(task), nil
	}
	text = quoteInput(message)
	id := saID(r.conversationKey(message), message.ID)
	if c.InputSenders == nil {
		c.InputSenders = map[string]string{}
	}
	c.InputSenders[id] = message.SenderID
	if c.InputMessages == nil {
		c.InputMessages = map[string]string{}
	}
	c.InputMessages[id] = message.ID
	if c.InputTexts == nil {
		c.InputTexts = map[string]string{}
	}
	c.InputTexts[id] = message.Text
	if !group {
		if c.AssistantID == "" && r.Workspaces != nil && r.Assistant != nil {
			spaces, err := r.Workspaces(ctx, actor)
			if err != nil {
				return Response{}, err
			}
			if len(spaces) > 0 {
				c.AssistantID = spaces[0].AssistantID
			}
		}
		if _, watched := c.Watches[assistantWatchKey(c.AssistantID)]; !watched {
			if err := r.startAssistantWatch(ctx, actor, c); err != nil {
				return Response{}, err
			}
		}
		if _, err := r.assistant(ctx, actor, c, http.MethodPost, "/inputs", map[string]any{"id": id, "source": "im", "text": text, "attachments": message.Attachments}); err != nil {
			return Response{}, err
		}
		return Response{InputID: id}, nil
	}
	if len(message.Attachments) > 0 {
		if _, err := r.Superagent.Request(ctx, actor, "POST", "/v1/media/grant", map[string]any{"ids": message.Attachments, "projectId": project}); err != nil {
			return Response{}, err
		}
	}
	input := map[string]any{"attachments": message.Attachments, "id": id, "threadId": id, "source": "im", "explicit": true, "text": text}
	if topic.TicketID != "" {
		task, found, err := r.saTask(ctx, actor, project, topic.TicketID)
		if err != nil {
			return Response{}, err
		}
		if !found {
			// The task is gone; treat the message as a new request.
			delete(c.SuperagentTargets, actor.ID)
		} else {

			input["threadId"] = task.ThreadID
			if task.Ended == nil || task.Ended.By != "human" {
				input["ticketId"] = task.ID
				if c.InputTickets == nil {
					c.InputTickets = map[string]string{}
				}
				c.InputTickets[id] = task.ID
			}
		}
	}
	if _, err := r.Superagent.Request(ctx, actor, http.MethodPost, saBase(project)+"/inputs", input); err != nil {
		return Response{}, err
	}
	r.rememberInput(c, project, id, actor.ID)
	return Response{InputID: id}, nil
}

func (r *Router) rememberInput(c *conversation, project, input, actor string) {
	if c.SuperagentInputs == nil {
		c.SuperagentInputs = map[string][]string{}
	}
	for _, previous := range c.SuperagentInputs[project] {
		if previous == input {
			return
		}
	}
	c.SuperagentInputs[project] = append(c.SuperagentInputs[project], input)
	if c.InputActors == nil {
		c.InputActors = map[string]string{}
	}
	c.InputActors[input] = actor
}

func (r *Router) saTask(ctx context.Context, actor model.Actor, project, ticket string) (superagentTask, bool, error) {
	tasks, err := r.saTasks(ctx, actor, project)
	if err != nil {
		return superagentTask{}, false, err
	}
	for _, task := range tasks {
		if task.ID == ticket {
			return task, true, nil
		}
	}
	return superagentTask{}, false, nil
}

// startAssistantWatch begins forwarding the assistant's replies from now on,
// without replaying what it said before this chat started using it.
func assistantWatchKey(id string) string {
	if id == "" {
		return "sa:wss"
	}
	return "sa:wss:" + id
}
func (r *Router) startAssistantWatch(ctx context.Context, actor model.Actor, c *conversation) error {
	if _, watched := c.Watches[assistantWatchKey(c.AssistantID)]; watched {
		return nil
	}
	raw, err := r.assistant(ctx, actor, c, http.MethodGet, "", nil)
	if err != nil {
		return err
	}
	var page struct {
		LatestSequence int `json:"latestSequence"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return err
	}
	if c.Watches == nil {
		c.Watches = map[string]string{}
	}
	c.Watches[assistantWatchKey(c.AssistantID)] = strconv.Itoa(page.LatestSequence)
	c.Watches["sa:entry"] = "im"
	return nil
}

// switchWorkspace lists the person's personal workspaces, or makes this
// private chat talk to the assistant of another one.
func (r *Router) switchWorkspace(ctx context.Context, actor model.Actor, c *conversation, choice string) (Response, error) {
	if r.Workspaces == nil || r.Assistant == nil {
		return say("当前部署不支持在钉钉里切换工作空间，请在 Relay 网页切换。"), nil
	}
	spaces, err := r.Workspaces(ctx, actor)
	if err != nil {
		return Response{}, err
	}
	if len(spaces) == 0 {
		return say("你还没有个人工作空间，请先在 Relay 网页登录一次。"), nil
	}
	current := c.AssistantID
	if current == "" {
		current = spaces[0].AssistantID
	}
	if choice == "" {
		lines := []string{"你的个人工作空间："}
		for i, space := range spaces {
			mark := ""
			if space.AssistantID == current {
				mark = "（当前）"
			}
			lines = append(lines, fmt.Sprintf("%d. %s%s", i+1, space.Name, mark))
		}
		lines = append(lines, "发送“/空间 序号”或“/空间 名称”切换。")
		return say(strings.Join(lines, "\n")), nil
	}
	var picked *model.PersonalWorkspace
	if n, err := strconv.Atoi(choice); err == nil && n >= 1 && n <= len(spaces) {
		picked = &spaces[n-1]
	}
	for i := range spaces {
		if picked == nil && spaces[i].Name == choice {
			picked = &spaces[i]
		}
	}
	if picked == nil {
		return say("没有找到这个工作空间。发送“/空间”查看列表。"), nil
	}
	if picked.AssistantID == current {
		return say("已经在「" + picked.Name + "」。"), nil
	}
	c.AssistantID = picked.AssistantID
	// Each workspace has its own assistant and memory. Follow the new one from
	// now on, and stop following the task the old one was discussing.
	// Keep the old cursor so already accepted work still replies to its source.
	delete(c.SuperagentTargets, actor.ID)
	if err := r.startAssistantWatch(ctx, actor, c); err != nil {
		return Response{}, err
	}
	return say("已切换到「" + picked.Name + "」。之后的消息会发给这个空间的个人助手。"), nil
}

// decideTopicPlan approves or rejects the plan the person was last shown.
func (r *Router) decideTopicPlan(ctx context.Context, actor model.Actor, c *conversation, topic superagentTarget, word string) (Response, error) {
	if topic.TicketID == "" || topic.PlanVersion == 0 {
		return say("当前没有等你决定的方案。收到方案后再回复“批准”或“拒绝”。"), nil
	}
	if r.SuperagentApprovals == nil {
		return Response{}, errors.New("批准服务未接入")
	}
	task, found, err := r.saTask(ctx, actor, topic.ProjectID, topic.TicketID)
	if err != nil {
		return Response{}, err
	}
	if !found || task.Ended != nil || task.Plan == nil || task.Plan.Version != topic.PlanVersion {
		return say("方案已经更新或任务已结束，之前那一版不能再决定。请等新的方案。"), nil
	}
	if saHasJSON(task.Plan.Approval) || task.PlanDecision != nil {
		return say("这一版方案已经有人做过决定了。"), nil
	}
	decision := "approve"
	if word == "拒绝" {
		decision = "reject"
	}
	if _, err := r.Superagent.DecidePlan(ctx, actor, topic.ProjectID, task.ID, topic.PlanVersion, decision, r.SuperagentApprovals); err != nil {
		return Response{}, err
	}
	topic.PlanVersion = 0
	c.SuperagentTargets[actor.ID] = topic
	if decision == "approve" {
		return say(fmt.Sprintf("已批准方案 v%d，开始执行。", task.Plan.Version)), nil
	}
	return say(fmt.Sprintf("已要求修订方案 v%d。请在下一条消息说明要改什么。", task.Plan.Version)), nil
}

// chooseSuperagent handles a card button. Only plan decisions use cards.
func (r *Router) chooseSuperagent(ctx context.Context, actor model.Actor, c *conversation, state model.State, choice Choice, action string) (Response, error) {
	if r.Superagent == nil {
		return say("Relay 的任务服务还没有连接上，请稍后再试。"), nil
	}
	actor = state.Actor
	if actor.ID == "" {
		return Response{}, errors.New("已关联的账号不可用")
	}
	visible := false
	for _, p := range state.Projects {
		visible = visible || p.ID == choice.ProjectID
	}
	if choice.Kind != "sa_approval" || !visible || (c.ConversationType == "2" && r.saGroupProject(*c, state) != choice.ProjectID) {
		return say("这个按钮已经失效。"), nil
	}
	if action != "批准" && action != "拒绝" {
		return say("请点“批准”或“拒绝”。"), nil
	}
	if c.SuperagentTargets == nil {
		c.SuperagentTargets = map[string]superagentTarget{}
	}
	return r.decideTopicPlan(ctx, actor, c, superagentTarget{ProjectID: choice.ProjectID, TicketID: choice.ID, PlanVersion: choice.Version}, action)
}
