import '../agents/agent_models.dart';

DateTime _time(Object? v) =>
    DateTime.tryParse(v?.toString() ?? '')?.toLocal() ??
    DateTime.fromMillisecondsSinceEpoch(0);

int _int(Object? v) => v is num ? v.toInt() : int.tryParse('$v') ?? 0;

/// One entry of the conversation with 调度助手: what the owner said, what
/// the assistant said, or a card for a task it handed out.
class DispatchMessage {
  final int seq;
  final String role; // user, assistant, card
  final String text;
  final int taskId;
  final bool error;
  final DateTime at;

  const DispatchMessage({
    required this.seq,
    required this.role,
    required this.text,
    this.taskId = 0,
    this.error = false,
    required this.at,
  });

  bool get mine => role == 'user';
  bool get isCard => role == 'card';

  factory DispatchMessage.fromJson(Map<String, dynamic> j) => DispatchMessage(
        seq: _int(j['seq']),
        role: j['role']?.toString() ?? 'assistant',
        text: j['text']?.toString() ?? '',
        taskId: _int(j['task_id']),
        error: j['error'] == true,
        at: _time(j['at']),
      );
}

/// Work handed to the AI on a host.
class DispatchTask {
  final int id;
  final String nodeId;
  final String host;
  final String threadId;
  final String agent;
  final String cwd;
  final String title;
  final String status;
  final String lastText;
  final List<AgentPending> pending;
  final String error;
  final DateTime updatedAt;

  const DispatchTask({
    required this.id,
    required this.nodeId,
    required this.host,
    required this.threadId,
    this.agent = 'claude',
    required this.cwd,
    required this.title,
    required this.status,
    this.lastText = '',
    this.pending = const [],
    this.error = '',
    required this.updatedAt,
  });

  bool get waiting => pending.isNotEmpty || status == 'waiting';
  bool get busy => status == 'running' || status == 'starting';

  String get hostName =>
      host.endsWith('.pb') ? host.substring(0, host.length - 3) : host;

  String get projectName {
    final parts = cwd.split(RegExp(r'[\\/]')).where((p) => p.isNotEmpty);
    return parts.isEmpty ? cwd : parts.last;
  }

  String get statusLabel => switch (status) {
        _ when waiting => '等你批准',
        'starting' => '正在启动',
        'running' => '正在做',
        'idle' => '做完了',
        'stopped' => '已停止',
        'error' => '出错了',
        _ => status,
      };

  factory DispatchTask.fromJson(Map<String, dynamic> j) => DispatchTask(
        id: _int(j['id']),
        nodeId: j['node_id']?.toString() ?? '',
        host: j['host']?.toString() ?? '',
        threadId: j['thread_id']?.toString() ?? '',
        agent: j['agent']?.toString() ?? 'claude',
        cwd: j['cwd']?.toString() ?? '',
        title: j['title']?.toString() ?? '',
        status: j['status']?.toString() ?? '',
        lastText: j['last_text']?.toString() ?? '',
        pending: [
          for (final p in (j['pending'] as List<dynamic>? ?? const []))
            if (p is Map) AgentPending.fromJson(p.cast())
        ],
        error: j['error']?.toString() ?? '',
        updatedAt: _time(j['updated_at']),
      );
}

/// What the phone shows of the conversation.
class DispatchSnapshot {
  final List<DispatchMessage> messages;
  final List<DispatchTask> tasks;
  final int version;
  final bool thinking;

  /// A model and key are set on the computer.
  final bool ready;

  /// This computer is the account's 主节点; when not, [primaryName] is.
  final bool primary;
  final String primaryName;

  const DispatchSnapshot({
    this.messages = const [],
    this.tasks = const [],
    this.version = -1,
    this.thinking = false,
    this.ready = true,
    this.primary = true,
    this.primaryName = '',
  });

  factory DispatchSnapshot.fromJson(Map<String, dynamic> j) => DispatchSnapshot(
        messages: [
          for (final m in (j['messages'] as List<dynamic>? ?? const []))
            if (m is Map) DispatchMessage.fromJson(m.cast())
        ],
        tasks: [
          for (final t in (j['tasks'] as List<dynamic>? ?? const []))
            if (t is Map) DispatchTask.fromJson(t.cast())
        ],
        version: _int(j['version']),
        thinking: j['thinking'] == true,
        ready: j['ready'] != false,
        primary: j['primary'] != false,
        primaryName: j['primary_name']?.toString() ?? '',
      );
}

/// The model the assistant talks with, as the computer's settings show it.
class DispatchSettings {
  final String provider; // deepseek, qwen, custom
  final String baseUrl;
  final String model;
  final String taskMode; // default, acceptEdits, plan
  final bool noConfirm;
  final bool hasKey;
  final String keyHint;

  const DispatchSettings({
    this.provider = 'deepseek',
    this.baseUrl = '',
    this.model = '',
    this.taskMode = 'default',
    this.noConfirm = false,
    this.hasKey = false,
    this.keyHint = '',
  });

  factory DispatchSettings.fromJson(Map<String, dynamic> j) => DispatchSettings(
        provider: j['provider']?.toString() ?? 'deepseek',
        baseUrl: j['base_url']?.toString() ?? '',
        model: j['model']?.toString() ?? '',
        taskMode: j['task_mode']?.toString() ?? 'default',
        noConfirm: j['no_confirm'] == true,
        hasKey: j['has_key'] == true,
        keyHint: j['key_hint']?.toString() ?? '',
      );
}

const dispatchProviders = {
  'deepseek': 'DeepSeek',
  'qwen': '通义千问',
  'custom': '其他（兼容 OpenAI 接口）',
};

const dispatchTaskModes = {
  'default': '逐项批准',
  'acceptEdits': '自动改文件，命令要批准',
  'plan': '只出方案',
};
