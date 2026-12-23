// 文档区 and the Wiki, as the node's /api/documents and /api/wiki give them.
// See the design doc 「rwc 文档区与 LLM Wiki 设计」 (2026-12-08).

DateTime? _time(Object? v) =>
    v is String && v.isNotEmpty ? DateTime.tryParse(v)?.toLocal() : null;

int _int(Object? v) => v is num ? v.toInt() : 0;

String _str(Object? v) => v is String ? v : '';

/// Where a document came from.
const docSourceUpload = 'upload';
const docSourceProject = 'project';
const docSourceImport = 'import';
const docSourceDisk = 'disk';
const docSourceWechat = 'wechat';

String docSourceLabel(String source) => switch (source) {
      docSourceUpload => '上传',
      docSourceProject => '项目归档',
      docSourceImport => '项目导入',
      docSourceDisk => '放进文件夹',
      docSourceWechat => '来自微信',
      _ => source,
    };

/// What 文档检索 made of a document's text.
String docTextLabel(String status) => switch (status) {
      'pending' => '待读取',
      'ok' => '已读取正文',
      'truncated' => '正文太长，读了前一部分',
      'none' => '没有文字（可能是扫描件）',
      'unsupported' => '这种格式读不了正文',
      'failed' => '读取失败',
      _ => status,
    };

class DocSourceRef {
  final String source;
  final String sourceRef;
  final DateTime? createdAt;

  const DocSourceRef(this.source, this.sourceRef, this.createdAt);

  factory DocSourceRef.fromJson(Map<String, dynamic> j) => DocSourceRef(
        _str(j['source']),
        _str(j['source_ref']),
        _time(j['created_at']),
      );
}

class Doc {
  final int id;
  final String folder;
  final String name;
  final String ext;
  final int size;
  final String source;
  final String sourceRef;

  /// A WeChat file: the chat's name.
  final String sourceName;
  final int rev;
  final String textStatus;
  final DateTime? sentAt;
  final DateTime? createdAt;
  final DateTime? updatedAt;
  final DateTime? deletedAt;

  /// A search hit: the words around the match.
  final String snippet;
  final List<DocSourceRef> sources;

  const Doc({
    required this.id,
    required this.folder,
    required this.name,
    this.ext = '',
    this.size = 0,
    this.source = docSourceUpload,
    this.sourceRef = '',
    this.sourceName = '',
    this.rev = 1,
    this.textStatus = '',
    this.sentAt,
    this.createdAt,
    this.updatedAt,
    this.deletedAt,
    this.snippet = '',
    this.sources = const [],
  });

  factory Doc.fromJson(Map<String, dynamic> j) => Doc(
        id: _int(j['id']),
        folder: _str(j['folder']),
        name: _str(j['name']),
        ext: _str(j['ext']),
        size: _int(j['size']),
        source: _str(j['source']),
        sourceRef: _str(j['source_ref']),
        sourceName: _str(j['source_name']),
        rev: _int(j['rev']),
        textStatus: _str(j['text_status']),
        sentAt: _time(j['sent_at']),
        createdAt: _time(j['created_at']),
        updatedAt: _time(j['updated_at']),
        deletedAt: _time(j['deleted_at']),
        snippet: _str(j['snippet']),
        sources: [
          for (final s in (j['sources'] as List<dynamic>? ?? const []))
            DocSourceRef.fromJson(s as Map<String, dynamic>),
        ],
      );

  bool get isWechat => source == docSourceWechat;

  /// When it last changed, or for a WeChat file when it was sent.
  DateTime? get when => sentAt ?? updatedAt ?? createdAt;

  /// Where it sits, said plainly: its folder, or the chat it came in.
  String get place {
    if (isWechat) {
      return sourceName.isEmpty ? '微信' : '微信「$sourceName」';
    }
    return folder.isEmpty ? '文档区' : folder;
  }
}

class DocVersion {
  final int rev;
  final int size;
  final String author;
  final DateTime? createdAt;

  const DocVersion(this.rev, this.size, this.author, this.createdAt);

  factory DocVersion.fromJson(Map<String, dynamic> j) => DocVersion(
        _int(j['rev']),
        _int(j['size']),
        _str(j['author']),
        _time(j['created_at']),
      );
}

class DocList {
  final List<Doc> docs;
  final bool textEnabled;

  /// The documents folder on this computer, for the desktop app only.
  final String root;

  const DocList(this.docs, {this.textEnabled = false, this.root = ''});
}

class DocFolder {
  final String path;
  final int count;
  const DocFolder(this.path, this.count);
}

class DocChat {
  final String chatId;
  final String name;
  final int count;
  const DocChat(this.chatId, this.name, this.count);
}

/// The 文档 page's left column: folders, the WeChat chats files came in,
/// and how far 文档检索 has got.
class DocOverview {
  final List<DocFolder> folders;
  final List<DocChat> chats;
  final Map<String, int> text;
  final bool textEnabled;

  const DocOverview({
    this.folders = const [],
    this.chats = const [],
    this.text = const {},
    this.textEnabled = false,
  });

  factory DocOverview.fromJson(Map<String, dynamic> j) => DocOverview(
        folders: [
          for (final f in (j['folders'] as List<dynamic>? ?? const []))
            DocFolder(_str((f as Map)['path']), _int(f['count'])),
        ],
        chats: [
          for (final c in (j['chats'] as List<dynamic>? ?? const []))
            DocChat(
                _str((c as Map)['chat_id']), _str(c['name']), _int(c['count'])),
        ],
        text: {
          for (final e
              in ((j['text'] as Map<String, dynamic>?) ?? const {}).entries)
            e.key: _int(e.value),
        },
        textEnabled: j['text_enabled'] == true,
      );

  /// "正文已读 120 份，待读 30 份" — or null when there is nothing to say.
  String? get textLine {
    if (!textEnabled) return '文档检索插件没开：只按文件名搜索';
    final done = (text['ok'] ?? 0) + (text['truncated'] ?? 0);
    final pending = text['pending'] ?? 0;
    if (done == 0 && pending == 0) return null;
    return pending > 0 ? '正文已读 $done 份，还有 $pending 份待读' : '正文已读 $done 份';
  }
}

class WikiRef {
  final String slug;
  final String title;
  final String kind;
  const WikiRef(this.slug, this.title, this.kind);

  factory WikiRef.fromJson(Map<String, dynamic> j) =>
      WikiRef(_str(j['slug']), _str(j['title']), _str(j['kind']));
}

class DocDetail {
  final Doc doc;
  final List<DocVersion> versions;
  final List<WikiRef> wiki;
  final bool textEnabled;

  /// The file on this computer, for the desktop app only.
  final String path;

  const DocDetail(
    this.doc,
    this.versions,
    this.wiki, {
    this.textEnabled = false,
    this.path = '',
  });

  factory DocDetail.fromJson(Map<String, dynamic> j) => DocDetail(
        Doc.fromJson(j['document'] as Map<String, dynamic>),
        [
          for (final v in (j['versions'] as List<dynamic>? ?? const []))
            DocVersion.fromJson(v as Map<String, dynamic>),
        ],
        [
          for (final w in (j['wiki'] as List<dynamic>? ?? const []))
            WikiRef.fromJson(w as Map<String, dynamic>),
        ],
        textEnabled: j['text_enabled'] == true,
        path: _str(j['path']),
      );
}

/// A file in a project folder that could go into 文档区.
class DocCandidate {
  final String path;
  final String project;
  final String rel;
  final String name;
  final int size;
  final DateTime? modified;
  bool archived;

  DocCandidate({
    required this.path,
    required this.project,
    required this.rel,
    required this.name,
    this.size = 0,
    this.modified,
    this.archived = false,
  });

  factory DocCandidate.fromJson(Map<String, dynamic> j) => DocCandidate(
        path: _str(j['path']),
        project: _str(j['project']),
        rel: _str(j['rel']),
        name: _str(j['name']),
        size: _int(j['size']),
        modified: j['modified'] is num
            ? DateTime.fromMillisecondsSinceEpoch(
                (j['modified'] as num).toInt() * 1000,
              )
            : null,
        archived: j['archived'] == true,
      );
}

/// An item of the projects root's cleanup list.
class ProjectRootItem {
  final String name;
  final String path;

  /// empty_chat, chat_no_files, unlisted or loose_file.
  final String kind;
  final int size;
  final DateTime? modified;

  /// A loose file 文档区 can hold, and whether it is already there.
  final bool document;
  final bool archived;

  const ProjectRootItem(
      {required this.name,
      required this.path,
      required this.kind,
      this.size = 0,
      this.modified,
      this.document = false,
      this.archived = false});

  factory ProjectRootItem.fromJson(Map<String, dynamic> j) => ProjectRootItem(
        name: _str(j['name']),
        path: _str(j['path']),
        kind: _str(j['kind']),
        size: _int(j['size']),
        modified: j['modified'] is num
            ? DateTime.fromMillisecondsSinceEpoch(
                (j['modified'] as num).toInt() * 1000)
            : null,
        document: j['document'] == true,
        archived: j['archived'] == true,
      );
}

/// What an upload did: a new document, a new version of one, nothing (same
/// content), or the same content already there under another name.
String docOutcomeLabel(String outcome) => switch (outcome) {
      'created' => '已存入',
      'version' => '已存为新版本',
      'unchanged' => '内容没变，没有存新版本',
      'duplicate' => '同样的内容已经在文档区里，记下了这个来源',
      _ => outcome,
    };

String wikiKindLabel(String kind) => switch (kind) {
      'person' => '人物',
      'trip' => '行程',
      'place' => '地点',
      'project' => '项目',
      'topic' => '主题',
      _ => kind,
    };

const wikiKinds = ['topic', 'project', 'person', 'place', 'trip'];

class WikiPage {
  final String slug;
  final String title;
  final String kind;
  final String body;
  final List<String> sources;
  final int rev;
  final String updatedBy;
  final DateTime? updatedAt;

  const WikiPage({
    required this.slug,
    this.title = '',
    this.kind = 'topic',
    this.body = '',
    this.sources = const [],
    this.rev = 0,
    this.updatedBy = '',
    this.updatedAt,
  });

  factory WikiPage.fromJson(Map<String, dynamic> j) => WikiPage(
        slug: _str(j['slug']),
        title: _str(j['title']),
        kind: _str(j['kind']),
        body: _str(j['body']),
        sources: [
          for (final s in (j['sources'] as List<dynamic>? ?? const []))
            s.toString(),
        ],
        rev: _int(j['rev']),
        updatedBy: _str(j['updated_by']),
        updatedAt: _time(j['updated_at']),
      );

  String get display => title.isEmpty ? slug : title;
}

class WikiSource {
  final String text;

  /// Cites a 文档区 document: its id, and its name while it is there.
  final int documentId;
  final String documentName;
  final bool missing;

  const WikiSource(
    this.text, {
    this.documentId = 0,
    this.documentName = '',
    this.missing = false,
  });

  factory WikiSource.fromJson(Map<String, dynamic> j) => WikiSource(
        _str(j['text']),
        documentId: _int(j['document_id']),
        documentName: _str(j['document_name']),
        missing: j['missing'] == true,
      );
}

class WikiPageView {
  final WikiPage page;
  final List<String> links;
  final List<String> missing;
  final List<String> backlinks;
  final List<WikiSource> sources;

  const WikiPageView(
    this.page,
    this.links,
    this.missing,
    this.backlinks,
    this.sources,
  );

  factory WikiPageView.fromJson(Map<String, dynamic> j) {
    List<String> strs(Object? v) => [
          for (final s in (v as List<dynamic>? ?? const [])) s.toString(),
        ];
    return WikiPageView(
      WikiPage.fromJson(j['page'] as Map<String, dynamic>),
      strs(j['links']),
      strs(j['missing']),
      strs(j['backlinks']),
      [
        for (final s in (j['sources'] as List<dynamic>? ?? const []))
          WikiSource.fromJson(s as Map<String, dynamic>),
      ],
    );
  }
}

class WikiRevision {
  final int rev;
  final String title;
  final String body;
  final String author;
  final bool deleted;
  final DateTime? createdAt;

  const WikiRevision(
    this.rev,
    this.title,
    this.body,
    this.author,
    this.deleted,
    this.createdAt,
  );

  factory WikiRevision.fromJson(Map<String, dynamic> j) => WikiRevision(
        _int(j['rev']),
        _str(j['title']),
        _str(j['body']),
        _str(j['author']),
        j['deleted'] == true,
        _time(j['created_at']),
      );
}

/// The body with [[slug]] and [[slug|text]] turned into links the page
/// catches (wiki:…), so the markdown view draws them as links.
String wikiLinkify(String body) =>
    body.replaceAllMapped(RegExp(r'\[\[([^\[\]|]+)(?:\|([^\[\]]+))?\]\]'), (m) {
      final slug = m[1]!.trim();
      final text = (m[2] ?? slug).trim();
      return '[$text](wiki:${Uri.encodeComponent(slug)})';
    });

/// The slug of a wiki: link, or null for any other.
String? wikiSlugOfLink(String url) =>
    url.startsWith('wiki:') ? Uri.decodeComponent(url.substring(5)) : null;

/// "1.2 MB", "340 KB".
String formatDocSize(int bytes) {
  if (bytes < 1024) return '$bytes B';
  if (bytes < 1024 * 1024) return '${(bytes / 1024).toStringAsFixed(0)} KB';
  if (bytes < 1024 * 1024 * 1024) {
    return '${(bytes / 1024 / 1024).toStringAsFixed(1)} MB';
  }
  return '${(bytes / 1024 / 1024 / 1024).toStringAsFixed(1)} GB';
}

/// Thrown when the node says no, with what it said.
class DocsException implements Exception {
  final String message;
  final int status;
  const DocsException(this.message, [this.status = 0]);
  @override
  String toString() => message;
}
