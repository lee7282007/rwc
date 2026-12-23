/// 电脑上的 AI: what the node's /api/agents says about the AI tools on a
/// computer and the conversations they have.
library;

/// Permission modes, in the order the phone offers them.
/// The permission modes, as Claude Code's desktop app offers them; a new
/// conversation starts in the first.
const agentModes = [
  'auto',
  'default',
  'acceptEdits',
  'plan',
  'bypassPermissions',
];

String agentModeLabel(String mode) => switch (mode) {
      'auto' => 'Auto',
      'default' => '逐项批准',
      'acceptEdits' => '自动接受编辑',
      'plan' => '计划模式',
      'bypassPermissions' => '跳过所有权限',
      _ => mode,
    };

String agentModeHint(String mode) => switch (mode) {
      'auto' => 'Claude 自己判断：安全的操作直接做，有风险的才问你',
      'default' => '改文件、跑命令之前都先问你',
      'acceptEdits' => '改文件不问，跑命令前问你',
      'plan' => '只看代码、给方案，不改任何东西',
      'bypassPermissions' => '什么都不问，直接做。只在你信得过的项目里用',
      _ => '',
    };

String agentStatusLabel(String status) => switch (status) {
      'starting' => '正在启动',
      'running' => '正在做',
      'waiting' => '等你决定',
      'idle' => '做完了',
      'stopped' => '已停下',
      'error' => '出错了',
      'queued' => '排队中',
      _ => status,
    };

DateTime _time(Object? v) =>
    DateTime.tryParse(v?.toString() ?? '')?.toLocal() ??
    DateTime.fromMillisecondsSinceEpoch(0);

Map<String, dynamic> _map(Object? v) =>
    v is Map ? v.cast<String, dynamic>() : <String, dynamic>{};

/// One request a tool is blocked on: an approval or a question.
class AgentPending {
  final String requestId;
  final String kind; // tool, question
  final String tool;
  final String summary;
  final Map<String, dynamic> input;
  final DateTime at;

  /// What 本次对话都允许 would allow from here on ("本次对话里 git 命令都
  /// 允许"); empty when the node does not offer it.
  final String always;

  const AgentPending({
    required this.requestId,
    required this.kind,
    required this.tool,
    required this.summary,
    this.input = const {},
    required this.at,
    this.always = '',
  });

  bool get isQuestion => kind == 'question';

  /// A question's offered answers, when Claude listed some.
  List<String> get options {
    final qs = input['questions'];
    if (qs is! List || qs.isEmpty || qs.first is! Map) return const [];
    final opts = (qs.first as Map)['options'];
    if (opts is! List) return const [];
    return [
      for (final o in opts)
        if (o is Map && o['label'] != null)
          o['label'].toString()
        else if (o is String)
          o,
    ];
  }

  /// Every question Claude asks in one go, with its answers to pick from.
  List<AgentQuestion> get questions {
    final qs = input['questions'];
    if (qs is! List) return const [];
    return [
      for (final q in qs)
        if (q is Map) AgentQuestion.fromJson(q.cast<String, dynamic>()),
    ];
  }

  /// Claude is done planning and asks to start (plan mode's ExitPlanMode).
  bool get isPlan => tool == 'ExitPlanMode';

  factory AgentPending.fromJson(Map<String, dynamic> j) => AgentPending(
        requestId: j['request_id']?.toString() ?? '',
        kind: j['kind']?.toString() ?? 'tool',
        tool: j['tool']?.toString() ?? '',
        summary: j['summary']?.toString() ?? '',
        input: _map(j['input']),
        at: _time(j['at']),
        always: j['always']?.toString() ?? '',
      );
}

/// One of Claude Code's slash commands: its own, a skill, a plugin's.
class AgentCommand {
  final String name;
  final String description;
  final String argumentHint;
  final List<String> aliases;
  final bool builtin;
  const AgentCommand({
    required this.name,
    this.description = '',
    this.argumentHint = '',
    this.aliases = const [],
    this.builtin = false,
  });

  factory AgentCommand.fromJson(Map<String, dynamic> j) => AgentCommand(
        name: j['name']?.toString() ?? '',
        description: j['description']?.toString() ?? '',
        argumentHint: j['argumentHint']?.toString() ?? '',
        aliases: [
          for (final a in (j['aliases'] as List<dynamic>? ?? const []))
            a.toString(),
        ],
        builtin: j['builtin'] == true,
      );
}

/// The commands that go with what is typed after /: names that start with
/// it first, then names and aliases that have it, then descriptions.
List<AgentCommand> matchAgentCommands(
  List<AgentCommand> all,
  String typed, {
  int limit = 8,
}) {
  final q = typed.toLowerCase();
  final starts = <AgentCommand>[],
      has = <AgentCommand>[],
      says = <AgentCommand>[];
  for (final c in all) {
    final n = c.name.toLowerCase();
    if (n.startsWith(q) ||
        c.aliases.any((a) => a.toLowerCase().startsWith(q))) {
      starts.add(c);
    } else if (n.contains(q)) {
      has.add(c);
    } else if (q.length >= 2 && c.description.toLowerCase().contains(q)) {
      says.add(c);
    }
  }
  return [...starts, ...has, ...says].take(limit).toList();
}

/// One of the questions an AskUserQuestion call puts to the owner.
class AgentQuestion {
  final String question;
  final String header;
  final List<({String label, String description})> options;
  final bool multiSelect;

  const AgentQuestion({
    required this.question,
    this.header = '',
    this.options = const [],
    this.multiSelect = false,
  });

  factory AgentQuestion.fromJson(Map<String, dynamic> j) => AgentQuestion(
        question: j['question']?.toString() ?? '',
        header: j['header']?.toString() ?? '',
        multiSelect: j['multiSelect'] == true,
        options: [
          for (final o in (j['options'] as List<dynamic>? ?? const []))
            if (o is Map && o['label'] != null)
              (
                label: o['label'].toString(),
                description: o['description']?.toString() ?? '',
              )
            else if (o is String)
              (label: o, description: ''),
        ],
      );
}

/// The owner's answers to [questions] as one message for Claude: each
/// question with what was picked and anything written.
String agentAnswerText(
  List<AgentQuestion> questions,
  List<Set<String>> picked,
  List<String> written,
) {
  final lines = <String>[];
  for (var i = 0; i < questions.length; i++) {
    final parts = [
      ...picked[i],
      if (written[i].trim().isNotEmpty) written[i].trim(),
    ];
    if (parts.isEmpty) continue;
    final q = questions[i];
    final name = q.question.isNotEmpty ? q.question : q.header;
    lines.add(
      questions.length == 1 ? parts.join('、') : '$name：${parts.join('、')}',
    );
  }
  return lines.join('\n');
}

class AgentThread {
  final String id;
  final String provider;
  final String cwd;
  final String title;
  final String status;
  final String mode;
  final String model;
  final String origin;
  final String lastText;
  final int lastSeq;
  final List<AgentPending> pending;
  final String error;
  final DateTime createdAt;
  final DateTime updatedAt;
  final bool live;
  final String resumeAt;
  final String nextNote;

  /// Filed away: left out of the lists until brought back.
  final bool archived;

  /// How hard the model thinks (low … max); '' is Claude Code's default.
  final String effort;

  /// Read from the 主节点's copy: its host is offline now. Not from a node.
  final bool offline;

  /// Its project, as the 主节点's copy names it ('' when not known).
  final String project;

  const AgentThread({
    required this.id,
    this.provider = 'claude',
    required this.cwd,
    this.title = '',
    required this.status,
    this.mode = 'default',
    this.model = '',
    this.origin = '',
    this.lastText = '',
    this.lastSeq = 0,
    this.pending = const [],
    this.error = '',
    required this.createdAt,
    required this.updatedAt,
    this.live = false,
    this.resumeAt = '',
    this.nextNote = '',
    this.archived = false,
    this.effort = '',
    this.offline = false,
    this.project = '',
  });

  /// This thread as the 主节点 keeps it while its host is away.
  AgentThread kept(String project) => AgentThread(
        id: id,
        provider: provider,
        cwd: cwd,
        title: title,
        // Its host is away: nothing runs or waits there now.
        status:
            status == 'running' || status == 'starting' || status == 'waiting'
                ? 'stopped'
                : status,
        mode: mode,
        model: model,
        origin: origin,
        lastText: lastText,
        lastSeq: lastSeq,
        error: error,
        createdAt: createdAt,
        updatedAt: updatedAt,
        resumeAt: resumeAt,
        nextNote: nextNote,
        archived: archived,
        effort: effort,
        offline: true,
        project: project,
      );

  bool get waiting => pending.isNotEmpty || status == 'waiting';
  bool get busy => status == 'running' || status == 'starting';

  /// Its messages wait while another host changes the project.
  bool get queued => status == 'queued';

  /// The project folder's own name.
  String get projectName {
    final parts = cwd.split(RegExp(r'[\\/]')).where((p) => p.isNotEmpty);
    return parts.isEmpty ? cwd : parts.last;
  }

  factory AgentThread.fromJson(Map<String, dynamic> j) => AgentThread(
        id: j['id']?.toString() ?? '',
        provider: j['provider']?.toString() ?? 'claude',
        cwd: j['cwd']?.toString() ?? '',
        title: j['title']?.toString() ?? '',
        status: j['status']?.toString() ?? 'stopped',
        mode: j['mode']?.toString() ?? 'default',
        model: j['model']?.toString() ?? '',
        origin: j['origin']?.toString() ?? '',
        lastText: j['last_text']?.toString() ?? '',
        lastSeq: (j['last_seq'] as num?)?.toInt() ?? 0,
        pending: [
          for (final p in (j['pending'] as List<dynamic>? ?? const []))
            if (p is Map) AgentPending.fromJson(p.cast()),
        ],
        error: j['error']?.toString() ?? '',
        createdAt: _time(j['created_at']),
        updatedAt: _time(j['updated_at']),
        live: j['live'] == true,
        resumeAt: j['resume_at']?.toString() ?? '',
        nextNote: j['next_note']?.toString() ?? '',
        archived: j['archived'] == true,
        effort: j['effort']?.toString() ?? '',
      );

  /// As the 项目 page keeps it on this computer between runs: what the
  /// list shows, not what waits on the owner ([pending] is left out).
  Map<String, dynamic> toJson() => {
        'id': id,
        'provider': provider,
        'cwd': cwd,
        'title': title,
        'status': status,
        'mode': mode,
        'model': model,
        'origin': origin,
        'last_text': lastText,
        'last_seq': lastSeq,
        'error': error,
        'created_at': createdAt.toUtc().toIso8601String(),
        'updated_at': updatedAt.toUtc().toIso8601String(),
        'resume_at': resumeAt,
        'next_note': nextNote,
        'archived': archived,
        'effort': effort,
        if (offline) 'offline': true,
        if (project.isNotEmpty) 'project': project,
      };
}

/// The order the phone lists conversations in: what waits on the owner,
/// then what is working, then the rest, newest first within each.
List<AgentThread> sortAgentThreads(Iterable<AgentThread> threads) {
  int rank(AgentThread t) => t.waiting ? 0 : (t.busy ? 1 : 2);
  final list = threads.toList();
  list.sort((a, b) {
    final r = rank(a).compareTo(rank(b));
    return r != 0 ? r : b.updatedAt.compareTo(a.updatedAt);
  });
  return list;
}

class AgentEvent {
  final int seq;
  final String kind;
  final String itemId;
  final Map<String, dynamic> data;
  final DateTime at;

  const AgentEvent({
    required this.seq,
    required this.kind,
    this.itemId = '',
    this.data = const {},
    required this.at,
  });

  String get text => data['text']?.toString() ?? '';

  factory AgentEvent.fromJson(Map<String, dynamic> j) => AgentEvent(
        seq: (j['seq'] as num?)?.toInt() ?? 0,
        kind: j['kind']?.toString() ?? '',
        itemId: j['item_id']?.toString() ?? '',
        data: _map(j['data']),
        at: _time(j['at']),
      );
}

class AgentPartial {
  final String text;

  /// The thinking still being written, before the answer.
  final String thinking;
  final int v;
  const AgentPartial({this.text = '', this.thinking = '', this.v = 0});

  factory AgentPartial.fromJson(Map<String, dynamic> j) => AgentPartial(
        text: j['text']?.toString() ?? '',
        thinking: j['thinking']?.toString() ?? '',
        v: (j['v'] as num?)?.toInt() ?? 0,
      );
}

class AgentView {
  final AgentThread thread;
  final List<AgentEvent> events;
  final AgentPartial partial;

  const AgentView({
    required this.thread,
    this.events = const [],
    this.partial = const AgentPartial(),
  });

  factory AgentView.fromJson(Map<String, dynamic> j) => AgentView(
        thread: AgentThread.fromJson(_map(j['thread'])),
        events: [
          for (final e in (j['events'] as List<dynamic>? ?? const []))
            if (e is Map) AgentEvent.fromJson(e.cast()),
        ],
        partial: AgentPartial.fromJson(_map(j['partial'])),
      );
}

class AgentProviderInfo {
  final String id;
  final String name;
  final bool available;
  final String version;
  final String problem;

  const AgentProviderInfo({
    required this.id,
    required this.name,
    this.available = false,
    this.version = '',
    this.problem = '',
  });

  factory AgentProviderInfo.fromJson(Map<String, dynamic> j) =>
      AgentProviderInfo(
        id: j['id']?.toString() ?? '',
        name: j['name']?.toString() ?? '',
        available: j['available'] == true,
        version: j['version']?.toString() ?? '',
        problem: j['problem']?.toString() ?? '',
      );
}

/// One rolling window of a Claude plan.
class AgentQuotaWindow {
  /// Share of the window used, 0–1.
  final double utilization;
  final DateTime? resetsAt;
  const AgentQuotaWindow({this.utilization = 0, this.resetsAt});

  factory AgentQuotaWindow.fromJson(Map<String, dynamic> j) => AgentQuotaWindow(
        utilization: (j['utilization'] as num?)?.toDouble() ?? 0,
        resetsAt: _when(j['resets_at']),
      );
}

/// What Claude Code last said about the plan of the account a computer
/// runs it as.
class AgentQuota {
  /// allowed, allowed_warning or rejected (used up until [resetsAt]).
  final String status;
  final DateTime? resetsAt;
  final AgentQuotaWindow? fiveHour;
  final AgentQuotaWindow? sevenDay;
  final DateTime? seenAt;

  /// Share of the tighter window still free (0–1) when the node read it out.
  final double left;

  const AgentQuota({
    this.status = '',
    this.resetsAt,
    this.fiveHour,
    this.sevenDay,
    this.seenAt,
    this.left = 0,
  });

  factory AgentQuota.fromJson(Map<String, dynamic> j) => AgentQuota(
        status: j['status']?.toString() ?? '',
        resetsAt: _when(j['resets_at']),
        fiveHour: j['five_hour'] is Map
            ? AgentQuotaWindow.fromJson(_map(j['five_hour']))
            : null,
        sevenDay: j['seven_day'] is Map
            ? AgentQuotaWindow.fromJson(_map(j['seven_day']))
            : null,
        seenAt: _when(j['seen_at']),
        left: (j['left'] as num?)?.toDouble() ?? 0,
      );
}

/// A time the node sent, or null for none (Go's zero time included).
DateTime? _when(Object? v) {
  final t = DateTime.tryParse(v?.toString() ?? '');
  return t == null || t.year < 2000 ? null : t.toLocal();
}

class AgentHost {
  final String name;
  final String platform;
  final bool operateEnabled;
  final List<AgentProviderInfo> providers;
  final AgentQuota? quota;

  /// Why the last quota probe failed, '' when it did not.
  final String quotaProblem;

  /// The host keeps project folders the same as the 主节点's around each
  /// turn, so it can take any project the 主节点 lends.
  final bool projectSync;

  /// Whether the Claude account here works; null from a node too old to
  /// say, or without Claude Code.
  final AgentLogin? login;

  const AgentHost({
    required this.name,
    this.platform = '',
    this.operateEnabled = false,
    this.providers = const [],
    this.quota,
    this.quotaProblem = '',
    this.projectSync = false,
    this.login,
  });

  AgentProviderInfo? get claude {
    for (final p in providers) {
      if (p.id == 'claude') return p;
    }
    return null;
  }

  bool get canStart => operateEnabled && (claude?.available ?? false);

  factory AgentHost.fromJson(Map<String, dynamic> j) => AgentHost(
        name: j['name']?.toString() ?? '',
        platform: j['platform']?.toString() ?? '',
        operateEnabled: j['operate_enabled'] == true,
        providers: [
          for (final p in (j['providers'] as List<dynamic>? ?? const []))
            if (p is Map) AgentProviderInfo.fromJson(p.cast()),
        ],
        quota: j['quota'] is Map ? AgentQuota.fromJson(_map(j['quota'])) : null,
        quotaProblem: j['quota_problem']?.toString() ?? '',
        projectSync: j['project_sync'] == true,
        login: j['login'] is Map ? AgentLogin.fromJson(_map(j['login'])) : null,
      );
}

/// Whether the Claude account a computer runs Claude Code as works.
class AgentLogin {
  /// ok, expired, none (not logged in) or unchecked.
  final String state;

  /// rwc (a login rwc keeps there) or claude (Claude Code's own).
  final String via;
  final String label;
  final DateTime? checkedAt;
  final String problem;

  const AgentLogin({
    required this.state,
    this.via = '',
    this.label = '',
    this.checkedAt,
    this.problem = '',
  });

  bool get ok => state == 'ok';

  factory AgentLogin.fromJson(Map<String, dynamic> j) => AgentLogin(
        state: j['state']?.toString() ?? '',
        via: j['via']?.toString() ?? '',
        label: j['label']?.toString() ?? '',
        checkedAt: _when(j['checked_at']),
        problem: j['problem']?.toString() ?? '',
      );
}

class AgentsSnapshot {
  final AgentHost host;
  final List<AgentThread> threads;
  final int version;

  const AgentsSnapshot({
    required this.host,
    this.threads = const [],
    this.version = 0,
  });

  factory AgentsSnapshot.fromJson(Map<String, dynamic> j) => AgentsSnapshot(
        host: AgentHost.fromJson(_map(j['host'])),
        threads: [
          for (final t in (j['threads'] as List<dynamic>? ?? const []))
            if (t is Map) AgentThread.fromJson(t.cast()),
        ],
        version: (j['version'] as num?)?.toInt() ?? 0,
      );
}

class AgentProject {
  final String path;
  final String name;
  final DateTime lastUsed;
  final String from;

  const AgentProject({
    required this.path,
    required this.name,
    required this.lastUsed,
    this.from = '',
  });

  factory AgentProject.fromJson(Map<String, dynamic> j) => AgentProject(
        path: j['path']?.toString() ?? '',
        name: j['name']?.toString() ?? '',
        lastUsed: _time(j['last_used']),
        from: j['from']?.toString() ?? '',
      );
}

/// Where a conversation that rwc did not start was started.
String agentSourceLabel(String source) => switch (source) {
      'desktop' => 'Claude 桌面端',
      'terminal' => '终端',
      'ide' => '编辑器',
      _ => '其他程序',
    };

/// A Claude Code conversation on the computer that was started outside
/// rwc: in the Claude desktop app, in a terminal.
class AgentDiskSession {
  final String id;
  final String provider;
  final String cwd;
  final String title;
  final String source; // desktop, terminal, ide, other
  final String lastText;
  final int size;
  final DateTime updatedAt;

  /// Written to just now: probably still open where it was started.
  final bool active;

  const AgentDiskSession({
    required this.id,
    this.provider = 'claude',
    required this.cwd,
    required this.title,
    this.source = 'other',
    this.lastText = '',
    this.size = 0,
    required this.updatedAt,
    this.active = false,
  });

  /// Started by a person rather than a script or another app.
  bool get byHand => source != 'other';

  String get projectName {
    final parts = cwd.split(RegExp(r'[\\/]')).where((p) => p.isNotEmpty);
    return parts.isEmpty ? cwd : parts.last;
  }

  factory AgentDiskSession.fromJson(Map<String, dynamic> j) => AgentDiskSession(
        id: j['id']?.toString() ?? '',
        provider: j['provider']?.toString() ?? 'claude',
        cwd: j['cwd']?.toString() ?? '',
        title: j['title']?.toString() ?? '',
        source: j['source']?.toString() ?? 'other',
        lastText: j['last_text']?.toString() ?? '',
        size: (j['size'] as num?)?.toInt() ?? 0,
        updatedAt: _time(j['updated_at']),
        active: j['active'] == true,
      );
}

/// A conversation started outside rwc, with its recent history.
class AgentSessionView {
  final AgentDiskSession session;
  final List<AgentEvent> events;

  const AgentSessionView({required this.session, this.events = const []});

  factory AgentSessionView.fromJson(Map<String, dynamic> j) => AgentSessionView(
        session: AgentDiskSession.fromJson(_map(j['session'])),
        events: [
          for (final e in (j['events'] as List<dynamic>? ?? const []))
            if (e is Map) AgentEvent.fromJson(e.cast()),
        ],
      );
}

/// One row of a conversation as the phone draws it.
sealed class AgentItem {
  const AgentItem();
}

class AgentUserItem extends AgentItem {
  final String text;

  /// The files sent with it.
  final List<AgentFile> files;

  /// Its place on the timeline.
  final int seq;

  /// The checkpoint just before it, which 从这里改 goes back to; null when
  /// there is none (an older conversation, or checkpoints off).
  final int? rewindTo;
  const AgentUserItem(this.text,
      {this.files = const [], this.seq = 0, this.rewindTo});
}

/// A file sent with a message, kept on the computer.
class AgentFile {
  final String name;
  final int size;
  final String mime;

  /// Shown to the model as a picture.
  final bool image;
  const AgentFile({
    required this.name,
    this.size = 0,
    this.mime = '',
    this.image = false,
  });

  factory AgentFile.fromJson(Map<String, dynamic> j) => AgentFile(
        name: j['name']?.toString() ?? '',
        size: (j['size'] as num?)?.toInt() ?? 0,
        mime: j['mime']?.toString() ?? '',
        image: j['image'] == true,
      );
}

/// The model's thinking before it answers. Empty when the model kept the
/// text to itself and only said that it thought.
class AgentThinkingItem extends AgentItem {
  final String text;
  final bool streaming;

  /// When it was written; null while it is still coming.
  final DateTime? at;
  const AgentThinkingItem(this.text, {this.streaming = false, this.at});

  bool get hidden => text.trim().isEmpty;
}

class AgentTextItem extends AgentItem {
  final String text;
  final bool streaming;

  /// When it was said; null while it is still coming.
  final DateTime? at;
  const AgentTextItem(this.text, {this.streaming = false, this.at});
}

/// A tool call with its result, once there is one.
class AgentToolItem extends AgentItem {
  final String id;
  final String tool;
  final String summary;
  final Map<String, dynamic> input;
  final String? output;
  final bool isError;

  /// What a subagent (the Task tool) did, oldest first.
  final List<AgentToolItem> children;

  /// When it was called, and when its result came back.
  final DateTime? at;
  final DateTime? doneAt;
  const AgentToolItem({
    required this.id,
    required this.tool,
    required this.summary,
    this.input = const {},
    this.output,
    this.isError = false,
    this.children = const [],
    this.at,
    this.doneAt,
  });

  AgentToolItem withResult(String output, bool isError, {DateTime? at}) =>
      AgentToolItem(
        id: id,
        tool: tool,
        summary: summary,
        input: input,
        output: output,
        isError: isError,
        children: children,
        at: this.at,
        doneAt: at,
      );

  AgentToolItem withChildren(List<AgentToolItem> children) => AgentToolItem(
        id: id,
        tool: tool,
        summary: summary,
        input: input,
        output: output,
        isError: isError,
        children: children,
        at: at,
        doneAt: doneAt,
      );
}

/// A one-line note: a turn ended, a request was answered, the mode changed.
class AgentNoteItem extends AgentItem {
  final String text;
  final bool problem;

  /// The end of a turn: drawn small under the answer, with a button to
  /// copy [reply], the turn's last message.
  final bool turnEnd;
  final String reply;

  /// At the end of a turn: the file changes made in it (Edit, MultiEdit,
  /// Write, a subagent's too) that went through, in order.
  final List<AgentToolItem> changes;

  /// At the end of a turn: the checkpoint stored after it, with what the
  /// turn changed in the folder.
  final AgentCheckpointMark? checkpoint;
  const AgentNoteItem(
    this.text, {
    this.problem = false,
    this.turnEnd = false,
    this.reply = '',
    this.changes = const [],
    this.checkpoint,
  });
}

/// A turn's checkpoint, as the line under the turn shows it.
class AgentCheckpointMark {
  final int cp;
  final int files;
  final int added;
  final int removed;
  const AgentCheckpointMark(
      {required this.cp, this.files = 0, this.added = 0, this.removed = 0});
}

/// A rewind: what it left out of the conversation, folded into one line,
/// and whether it can still be taken back.
class AgentRewindItem extends AgentItem {
  final int seq;
  final bool files;
  final bool conversation;
  final bool canUndo;

  /// The turns it left out.
  final int turns;
  final List<AgentItem> hidden;
  const AgentRewindItem({
    required this.seq,
    required this.files,
    required this.conversation,
    required this.canUndo,
    this.turns = 0,
    this.hidden = const [],
  });
}

/// One file in a checkpoint's changes.
class AgentFileDiff {
  final String path;
  final String status; // added, modified, deleted
  final int added;
  final int removed;
  final bool binary;
  final bool cut;
  final String patch;
  const AgentFileDiff({
    required this.path,
    this.status = 'modified',
    this.added = 0,
    this.removed = 0,
    this.binary = false,
    this.cut = false,
    this.patch = '',
  });

  factory AgentFileDiff.fromJson(Map<String, dynamic> j) => AgentFileDiff(
        path: j['path']?.toString() ?? '',
        status: j['status']?.toString() ?? 'modified',
        added: (j['added'] as num?)?.toInt() ?? 0,
        removed: (j['removed'] as num?)?.toInt() ?? 0,
        binary: j['binary'] == true,
        cut: j['cut'] == true,
        patch: j['patch']?.toString() ?? '',
      );
}

/// What a turn changed, or what going back to a checkpoint would.
class AgentCheckpointDiff {
  final int cp;
  final List<AgentFileDiff> files;

  /// Going back: files changed by hand or by another conversation since
  /// this one's last turn. They go back too.
  final List<String> foreign;

  /// The checkpoint was first taken in the middle of a conversation older
  /// than checkpoints: only the files can go back to it.
  final bool legacy;
  const AgentCheckpointDiff(
      {required this.cp,
      this.files = const [],
      this.foreign = const [],
      this.legacy = false});

  factory AgentCheckpointDiff.fromJson(Map<String, dynamic> j) =>
      AgentCheckpointDiff(
        cp: (j['cp'] as num?)?.toInt() ?? 0,
        files: [
          for (final f in (j['files'] as List<dynamic>? ?? const []))
            if (f is Map) AgentFileDiff.fromJson(f.cast()),
        ],
        foreign: [
          for (final f in (j['foreign'] as List<dynamic>? ?? const []))
            f.toString(),
        ],
        legacy: j['legacy'] == true,
      );
}

/// The tools whose changes the turn's change panel shows.
const agentEditTools = {'Edit', 'MultiEdit', 'Write'};

/// [items] with each turn's end carrying the file changes made in it.
List<AgentItem> _withTurnChanges(List<AgentItem> items) {
  var turn = <AgentToolItem>[];
  void take(AgentToolItem t) {
    if (agentEditTools.contains(t.tool) && t.output != null && !t.isError) {
      turn.add(t);
    }
    t.children.forEach(take);
  }

  for (var i = 0; i < items.length; i++) {
    final it = items[i];
    if (it is AgentUserItem) {
      turn = [];
    } else if (it is AgentToolItem) {
      take(it);
    } else if (it is AgentNoteItem && it.turnEnd) {
      if (turn.isNotEmpty) {
        items[i] = AgentNoteItem(
          it.text,
          problem: it.problem,
          turnEnd: true,
          reply: it.reply,
          changes: List.unmodifiable(turn),
          checkpoint: it.checkpoint,
        );
      }
      turn = [];
    }
  }
  return items;
}

/// The AI at work between a message and its answer, as Claude Code's
/// desktop app draws it: its thinking, its tool calls and what it said on
/// the way, one after another, as one line that opens onto each step:
/// "思考 2 次 · 读了 3 个文件 · 运行了 2 条命令".
class AgentWorkItem extends AgentItem {
  /// In order: [AgentThinkingItem], [AgentToolItem] and [AgentTextItem].
  final List<AgentItem> steps;
  const AgentWorkItem(this.steps);

  List<AgentToolItem> get tools => [
        for (final s in steps)
          if (s is AgentToolItem) s,
      ];

  /// How many times it thought.
  int get thoughts => steps.whereType<AgentThinkingItem>().length;

  /// A call in it has no result yet, or a step is still being written.
  bool get running => steps.any(
        (s) => switch (s) {
          AgentToolItem(output: null) => true,
          AgentThinkingItem(streaming: true) => true,
          AgentTextItem(streaming: true) => true,
          _ => false,
        },
      );
  int get errors => tools.where((t) => t.isError).length;

  /// Its line: how often it thought, then what its tool calls did.
  String get summary => [
        if (thoughts > 0) '思考 $thoughts 次',
        agentWorkSummary(tools),
      ].where((s) => s.isNotEmpty).join(' · ');

  /// From its first step to the end of its last; null when its steps carry
  /// no times.
  Duration? get took {
    DateTime? first, last;
    for (final s in steps) {
      final (DateTime? start, DateTime? end) = switch (s) {
        AgentToolItem(:final at, :final doneAt) => (at, doneAt ?? at),
        AgentThinkingItem(:final at) => (at, at),
        AgentTextItem(:final at) => (at, at),
        _ => (null, null),
      };
      if (start != null && (first == null || start.isBefore(first))) {
        first = start;
      }
      if (end != null && (last == null || end.isAfter(last))) last = end;
    }
    if (first == null || last == null) return null;
    return last.difference(first);
  }
}

/// "工作了 42 秒" for finished work; null when it took under a second or
/// its time is unknown.
String? agentWorkTook(AgentWorkItem w) {
  final d = w.took;
  if (d == null || d.inSeconds < 1) return null;
  return '工作了 ${agentElapsed(d)}';
}

/// What a group of tool calls did, in a few words.
String agentWorkSummary(List<AgentToolItem> tools) {
  final read = <String>{}, changed = <String>{};
  var commands = 0, searches = 0, web = 0, tasks = 0, other = 0;
  for (final t in tools) {
    final path = t.input['file_path']?.toString() ??
        t.input['notebook_path']?.toString() ??
        t.summary;
    switch (t.tool) {
      case 'Read' || 'NotebookRead':
        read.add(path);
      case 'Edit' || 'MultiEdit' || 'Write' || 'NotebookEdit':
        changed.add(path);
      case 'Bash' || 'BashOutput' || 'KillShell' || 'KillBash':
        commands++;
      case 'Grep' || 'Glob' || 'LS':
        searches++;
      case 'WebFetch' || 'WebSearch':
        web++;
      case 'Task' || 'Agent':
        tasks++;
      default:
        other++;
    }
  }
  return [
    if (read.isNotEmpty) '读了 ${read.length} 个文件',
    if (changed.isNotEmpty) '改了 ${changed.length} 个文件',
    if (commands > 0) '运行了 $commands 条命令',
    if (searches > 0) '搜索了 $searches 次',
    if (web > 0) '上网 $web 次',
    if (tasks > 0) '派了 $tasks 个子任务',
    if (other > 0) '用了 $other 次工具',
  ].join(' · ');
}

/// [items] with each run of the AI's work folded into one [AgentWorkItem],
/// as T3 Code's work log shows it: thinking and tool calls one after
/// another, and what it said between them on the way ("我先看看…"). What
/// it says last, with no more work after it, is its answer and stays out.
/// A single step folds too, so every turn reads the same. The task list as
/// it stands last stays out, where the owner follows the work by it; its
/// earlier versions are steps.
List<AgentItem> groupAgentWork(List<AgentItem> items) {
  var lastTodo = -1;
  for (var k = items.length - 1; k >= 0; k--) {
    final i = items[k];
    if (i is AgentToolItem && i.tool == 'TodoWrite') {
      lastTodo = k;
      break;
    }
  }
  bool isStep(int k) {
    final i = items[k];
    if (i is AgentThinkingItem) return true;
    if (i is AgentToolItem) return i.tool != 'TodoWrite' || k != lastTodo;
    return false;
  }

  // As the Claude app shows a turn: what it thinks and what it says on the
  // way stand in the text; only the tool calls between them fold, each run
  // of them into one line (「运行了 2 条命令 · 读了 2 个文件」).
  final out = <AgentItem>[];
  final run = <AgentItem>[];
  void flush() {
    if (run.isNotEmpty) out.add(AgentWorkItem(List.of(run)));
    run.clear();
  }

  for (var k = 0; k < items.length; k++) {
    final i = items[k];
    if (isStep(k) && i is AgentToolItem) {
      run.add(i);
    } else {
      flush();
      out.add(i);
    }
  }
  flush();
  return out;
}

/// When the turn now under way started: the owner's first message after
/// the last turn ended. Null when there is none.
DateTime? agentTurnStartedAt(List<AgentEvent> events) {
  DateTime? start;
  for (final e in events) {
    if (e.kind == 'turn_done') {
      start = null;
    } else if (e.kind == 'user') {
      start ??= e.at;
    }
  }
  return start;
}

/// What the owner said, oldest first: what ↑ in the box brings back.
List<String> agentSentTexts(List<AgentEvent> events) => [
      for (final e in events)
        if (e.kind == 'user' &&
            e.text.trim().isNotEmpty &&
            !agentNoteForClaude(e))
          e.text,
    ];

/// A message rwc sent Claude, not the owner: the note a conversation
/// moved to another computer goes on with. Older nodes did not mark it, so
/// it is also known by its words.
bool agentNoteForClaude(AgentEvent e) =>
    e.kind == 'user' &&
    (e.data['hidden'] == true ||
        (e.text.startsWith('（rwc：') && e.text.contains('转到这台电脑接着做')));

/// The timeline as rows: each tool result folds into its call, and the text
/// still being written comes last.
List<AgentItem> agentItems(List<AgentEvent> events, AgentPartial partial) {
  // Rewinds still standing, and the entries their conversation part left out.
  final undone = <int>{
    for (final e in events)
      if (e.kind == 'rewind_undone') (e.data['seq'] as num?)?.toInt() ?? -1,
  };
  final ranges = <(int, int)>[
    for (final e in events)
      if (e.kind == 'rewind' &&
          e.data['conversation'] == true &&
          !undone.contains(e.seq))
        (
          (e.data['hidden_from'] as num?)?.toInt() ?? 0,
          (e.data['hidden_to'] as num?)?.toInt() ?? -1,
        ),
  ];
  bool hiddenSeq(int seq) => ranges.any((r) => seq >= r.$1 && seq <= r.$2);
  final lastUser = events
      .lastWhere((e) => e.kind == 'user',
          orElse: () => AgentEvent(seq: -1, kind: '', at: DateTime(0)))
      .seq;
  // The newest rewind still standing is the only one that can be taken back.
  final newestRewind = events
      .where((e) => e.kind == 'rewind' && !undone.contains(e.seq))
      .fold<int>(-1, (m, e) => e.seq > m ? e.seq : m);
  int? lastCp;
  final items = <AgentItem>[];
  final toolAt = <String, int>{};
  // A subagent's calls, by the Task call they belong to.
  final kids = <String, List<AgentToolItem>>{};
  final kidAt = <String, (String, int)>{};
  for (final e in events) {
    if (hiddenSeq(e.seq)) continue;
    final parent = e.data['parent']?.toString() ?? '';
    if (parent.isNotEmpty && e.kind == 'tool_call') {
      final list = kids.putIfAbsent(parent, () => []);
      kidAt[e.itemId] = (parent, list.length);
      list.add(
        AgentToolItem(
          id: e.itemId,
          tool: e.data['tool']?.toString() ?? '',
          summary: e.data['summary']?.toString() ?? '',
          input: _map(e.data['input']),
          at: e.at,
        ),
      );
      continue;
    }
    if (parent.isNotEmpty && e.kind == 'tool_result') {
      final at = kidAt[e.itemId];
      if (at != null) {
        kids[at.$1]![at.$2] = kids[at.$1]![at.$2].withResult(
          e.data['output']?.toString() ?? '',
          e.data['is_error'] == true,
          at: e.at,
        );
      }
      continue;
    }
    switch (e.kind) {
      case 'user' when agentNoteForClaude(e):
        break;
      case 'user':
        items.add(
          AgentUserItem(
            e.text,
            seq: e.seq,
            rewindTo: lastCp,
            files: [
              for (final f in (e.data['files'] as List<dynamic>? ?? const []))
                if (f is Map) AgentFile.fromJson(f.cast<String, dynamic>()),
            ],
          ),
        );
      case 'assistant':
        items.add(AgentTextItem(e.text, at: e.at));
      case 'thinking':
        items.add(AgentThinkingItem(e.text, at: e.at));
      case 'tool_call':
        toolAt[e.itemId] = items.length;
        items.add(
          AgentToolItem(
            id: e.itemId,
            tool: e.data['tool']?.toString() ?? '',
            summary: e.data['summary']?.toString() ?? '',
            input: _map(e.data['input']),
            at: e.at,
          ),
        );
      case 'tool_result':
        final output = e.data['output']?.toString() ?? '';
        final isError = e.data['is_error'] == true;
        final at = toolAt[e.itemId];
        if (at != null && items[at] is AgentToolItem) {
          items[at] = (items[at] as AgentToolItem)
              .withResult(output, isError, at: e.at);
        } else {
          items.add(
            AgentToolItem(
              id: e.itemId,
              tool: '工具',
              summary: '',
              output: output,
              isError: isError,
              at: e.at,
              doneAt: e.at,
            ),
          );
        }
      case 'approval':
        final summary = e.data['summary']?.toString() ?? '';
        final tool = e.data['tool']?.toString() ?? '';
        items.add(
          AgentNoteItem(
            e.data['kind'] == 'question'
                ? '它问你：$summary'
                : '请你批准：$tool${summary.isEmpty ? '' : ' · $summary'}',
          ),
        );
      case 'approval_done':
        final d = e.data['decision']?.toString();
        final msg = e.data['message']?.toString() ?? '';
        final always = e.data['always']?.toString() ?? '';
        // Let through by a rule the owner just gave: said once, above.
        if (e.data['auto'] == true) break;
        items.add(
          AgentNoteItem(switch (d) {
            'allow' when always.isNotEmpty => '你允许了，$always',
            'allow' => '你允许了',
            'answer' => msg.isEmpty ? '你跳过了这个问题' : '你回答：$msg',
            _ => msg.isEmpty ? '你拒绝了' : '你拒绝了：$msg',
          }),
        );
      case 'turn_done':
        final ms = (e.data['duration_ms'] as num?)?.toInt() ?? 0;
        final secs = ms >= 1000
            ? ' · ${(ms / 1000).toStringAsFixed(ms >= 10000 ? 0 : 1)} 秒'
            : '';
        final isError = e.data['is_error'] == true;
        var reply = '';
        for (var i = items.length - 1; i >= 0; i--) {
          final it = items[i];
          if (it is AgentUserItem) break;
          if (it is AgentTextItem) {
            reply = it.text;
            break;
          }
        }
        items.add(
          AgentNoteItem(
            isError ? '这一轮没做成$secs' : '这一轮做完了$secs',
            problem: isError,
            turnEnd: true,
            reply: reply,
          ),
        );
      case 'checkpoint':
        final cp = (e.data['cp'] as num?)?.toInt() ?? 0;
        lastCp = cp;
        if (cp > 0) {
          for (var i = items.length - 1; i >= 0; i--) {
            final it = items[i];
            if (it is AgentUserItem) break;
            if (it is AgentNoteItem && it.turnEnd) {
              items[i] = AgentNoteItem(
                it.text,
                problem: it.problem,
                turnEnd: true,
                reply: it.reply,
                changes: it.changes,
                checkpoint: AgentCheckpointMark(
                  cp: cp,
                  files: (e.data['files'] as num?)?.toInt() ?? 0,
                  added: (e.data['added'] as num?)?.toInt() ?? 0,
                  removed: (e.data['removed'] as num?)?.toInt() ?? 0,
                ),
              );
              break;
            }
          }
        }
      case 'rewind':
        if (undone.contains(e.seq)) break;
        final conversation = e.data['conversation'] == true;
        final from = (e.data['hidden_from'] as num?)?.toInt() ?? 0;
        final to = (e.data['hidden_to'] as num?)?.toInt() ?? -1;
        final left = conversation
            ? [
                for (final h in events)
                  if (h.seq >= from && h.seq <= to) h
              ]
            : <AgentEvent>[];
        items.add(AgentRewindItem(
          seq: e.seq,
          files: e.data['files'] == true,
          conversation: conversation,
          canUndo: lastUser < e.seq && e.seq == newestRewind,
          turns: left.where((h) => h.kind == 'turn_done').length,
          hidden: conversation
              ? groupAgentWork(agentItems(left, const AgentPartial(v: 0)))
              : const [],
        ));
        if (conversation) {
          lastCp = (e.data['to_cp'] as num?)?.toInt() ?? lastCp;
        }
      case 'rewind_undone':
        items.add(const AgentNoteItem('撤销了一次退回'));
      case 'notice':
        items.add(AgentNoteItem(e.text));
      case 'error':
        items.add(AgentNoteItem(e.text, problem: true));
      case 'session':
        // Shown once: which model answers.
        final model = e.data['model']?.toString() ?? '';
        if (!items.any(
          (i) => i is AgentNoteItem && i.text.startsWith('Claude Code 已连接'),
        )) {
          items.add(
            AgentNoteItem('Claude Code 已连接${model.isEmpty ? '' : '（$model）'}'),
          );
        }
    }
  }
  if (kids.isNotEmpty) {
    for (var i = 0; i < items.length; i++) {
      final it = items[i];
      if (it is AgentToolItem && kids[it.id] != null) {
        items[i] = it.withChildren(List.unmodifiable(kids[it.id]!));
      }
    }
  }
  _withTurnChanges(items);
  if (partial.thinking.trim().isNotEmpty) {
    items.add(AgentThinkingItem(partial.thinking, streaming: true));
  }
  if (partial.text.trim().isNotEmpty) {
    items.add(AgentTextItem(partial.text, streaming: true));
  }
  return items;
}

/// "12 秒", "3 分 05 秒", "1 小时 02 分".
String agentElapsed(Duration d) {
  if (d.isNegative) d = Duration.zero;
  final s = d.inSeconds;
  if (s < 60) return '$s 秒';
  if (s < 3600) return '${s ~/ 60} 分 ${(s % 60).toString().padLeft(2, '0')} 秒';
  return '${s ~/ 3600} 小时 ${((s % 3600) ~/ 60).toString().padLeft(2, '0')} 分';
}

/// "刚刚", "5 分钟前", "3 小时前", "2 天前".
String agentAgo(DateTime t, DateTime now) {
  final d = now.difference(t);
  if (d.inMinutes < 1) return '刚刚';
  if (d.inHours < 1) return '${d.inMinutes} 分钟前';
  if (d.inDays < 1) return '${d.inHours} 小时前';
  return '${d.inDays} 天前';
}
