// The people the node recognized in photos, as its loopback 人物 API sends
// them. Every fromJson is tolerant: a missing list reads as empty, a missing
// number as 0, a missing string as ''. Times are UTC instants; pages show
// them in the home zone (photo_time.dart), never in the Mac's zone.

String _str(Map<String, dynamic> j, String k) {
  final v = j[k];
  return v is String ? v : '';
}

int _int(Map<String, dynamic> j, String k) {
  final v = j[k];
  return v is num ? v.toInt() : 0;
}

bool _bool(Map<String, dynamic> j, String k) => j[k] == true;

DateTime? _time(Map<String, dynamic> j, String k) {
  final v = j[k];
  return v is String && v.isNotEmpty ? DateTime.parse(v) : null;
}

Map<String, dynamic>? _map(Map<String, dynamic> j, String k) {
  final v = j[k];
  return v is Map ? v.cast<String, dynamic>() : null;
}

List<String> _strings(Map<String, dynamic> j, String k) {
  final v = j[k];
  return v is List
      ? [
          for (final e in v)
            if (e is String) e
        ]
      : <String>[];
}

List<T> _list<T>(
    Map<String, dynamic> j, String k, T Function(Map<String, dynamic>) read) {
  final v = j[k];
  if (v is! List) return <T>[];
  return [
    for (final e in v)
      if (e is Map) read(e.cast<String, dynamic>()),
  ];
}

/// One face, as the node names it: the face index's id (for the crop and
/// the request) and the photo and box, which the node keys the user's marks
/// on. The box is normalized [0,1] with a top-left origin.
class FaceRef {
  const FaceRef({
    required this.faceId,
    required this.photoId,
    required this.x,
    required this.y,
    required this.w,
    required this.h,
    this.confirmed = false,
  });

  factory FaceRef.fromJson(Map<String, dynamic> j) {
    final box = j['box'];
    double at(int i) => box is List && i < box.length && box[i] is num
        ? (box[i] as num).toDouble()
        : 0;
    return FaceRef(
      faceId: _int(j, 'face_id'),
      photoId: _str(j, 'photo_id'),
      x: at(0),
      y: at(1),
      w: at(2),
      h: at(3),
      confirmed: _bool(j, 'confirmed'),
    );
  }

  final int faceId;
  final String photoId;
  final double x, y, w, h;

  /// Marked by the user (or by one of their actions) as this person.
  final bool confirmed;

  /// The request shape: {"face_id", "photo_id", "box": [x, y, w, h]}.
  Map<String, dynamic> toJson() => {
        'face_id': faceId,
        'photo_id': photoId,
        'box': [x, y, w, h],
      };

  /// The box as the crop URL takes it: "0.4100,0.2200,0.1200,0.1600".
  String get boxParam =>
      [x, y, w, h].map((v) => v.toStringAsFixed(4)).join(',');
}

/// A person (`p-<uuid>`) or an unnamed group (`g-<n>`) on the 人物 page.
/// Name, 称呼 and "me" are the effective ones: a merged person's count for
/// the person it was merged into.
class PersonCard {
  const PersonCard({
    required this.key,
    this.name = '',
    this.aliases = const [],
    this.isMe = false,
    this.hidden = false,
    this.named = false,
    this.photoCount = 0,
    this.faceCount = 0,
    this.coMe = 0,
    this.cover,
    this.lastAt,
  });

  factory PersonCard.fromJson(Map<String, dynamic> j) {
    final cover = _map(j, 'cover');
    return PersonCard(
      key: _str(j, 'key'),
      name: _str(j, 'name'),
      aliases: _strings(j, 'aliases'),
      isMe: _bool(j, 'is_me'),
      hidden: _bool(j, 'hidden'),
      named: _bool(j, 'named'),
      photoCount: _int(j, 'photo_count'),
      faceCount: _int(j, 'face_count'),
      coMe: _int(j, 'co_me'),
      cover: cover == null ? null : FaceRef.fromJson(cover),
      lastAt: _time(j, 'last_at'),
    );
  }

  final String key;
  final String name;

  /// 称呼, such as 妈妈.
  final List<String> aliases;
  final bool isMe;
  final bool hidden;
  final bool named;
  final int photoCount;
  final int faceCount;

  /// Moments shared with "me".
  final int coMe;

  /// The clearest face; null when the person has no face of their own.
  final FaceRef? cover;
  final DateTime? lastAt;

  /// The name, else 我 for the user, else 未命名.
  String get displayName => name.isNotEmpty ? name : (isMe ? '我' : '未命名');
}

/// "这是你吗？": the likeliest "me" and a few of its faces.
class MePrompt {
  const MePrompt({required this.key, this.faces = const []});

  factory MePrompt.fromJson(Map<String, dynamic> j) => MePrompt(
        key: _str(j, 'key'),
        faces: _list(j, 'faces', FaceRef.fromJson),
      );

  final String key;
  final List<FaceRef> faces;
}

/// GET /people.
class PeopleOverview {
  const PeopleOverview({
    this.enabled = false,
    this.ready = false,
    this.done = 0,
    this.total = 0,
    this.mePrompt,
    this.unnamedFrequent = 0,
    this.people = const [],
    this.others = const [],
    this.othersTotal = 0,
    this.hidden = const [],
    this.undoSummary,
    this.wechatSuggestionPeople = 0,
    this.wechatSuggestionFirst = '',
  });

  factory PeopleOverview.fromJson(Map<String, dynamic> j) {
    final progress = _map(j, 'progress') ?? const <String, dynamic>{};
    final me = _map(j, 'me_prompt');
    final undo = _map(j, 'undo');
    return PeopleOverview(
      enabled: _bool(j, 'enabled'),
      ready: _bool(j, 'ready'),
      done: _int(progress, 'done'),
      total: _int(progress, 'total'),
      mePrompt: me == null ? null : MePrompt.fromJson(me),
      unnamedFrequent: _int(j, 'unnamed_frequent'),
      people: _list(j, 'people', PersonCard.fromJson),
      others: _list(j, 'others', PersonCard.fromJson),
      othersTotal: _int(j, 'others_total'),
      hidden: _list(j, 'hidden', PersonCard.fromJson),
      undoSummary: undo == null ? null : _str(undo, 'summary'),
      wechatSuggestionPeople: _int(j, 'wechat_suggestion_people'),
      wechatSuggestionFirst: _str(j, 'wechat_suggestion_first'),
    );
  }

  /// The 人物识别 switch.
  final bool enabled;

  /// A first grouping has run.
  final bool ready;
  final int done;
  final int total;
  final MePrompt? mePrompt;

  /// Unnamed people who show up often.
  final int unnamedFrequent;

  /// Me, then named people, then unnamed people shown on their own.
  final List<PersonCard> people;

  /// 其他人: seen once or twice (at most 200 of [othersTotal]).
  final List<PersonCard> others;
  final int othersTotal;
  final List<PersonCard> hidden;

  /// What 撤销 would undo; null when there is nothing to undo.
  final String? undoSummary;

  /// Named people (not "me", not hidden) the node has WeChat suggestions
  /// for, and the key of the first of them in [people]'s order ('' when
  /// none): 有 N 个人可能对得上微信联系人 opens it.
  final int wechatSuggestionPeople;
  final String wechatSuggestionFirst;
}

/// Photos of a person in one year (home zone).
class YearCount {
  const YearCount({required this.year, required this.count});

  factory YearCount.fromJson(Map<String, dynamic> j) =>
      YearCount(year: _int(j, 'year'), count: _int(j, 'count'));

  final int year;
  final int count;
}

/// A contact a person is linked to, or one the picker offers.
class PersonLink {
  const PersonLink({
    required this.kind,
    required this.ref,
    this.name = '',
    this.subtitle = '',
    this.auto = false,
  });

  factory PersonLink.fromJson(Map<String, dynamic> j) => PersonLink(
        kind: _str(j, 'kind'),
        ref: _str(j, 'ref'),
        name: _str(j, 'name'),
        subtitle: _str(j, 'subtitle'),
        auto: _bool(j, 'auto'),
      );

  /// "phone_contact" or "wechat".
  final String kind;

  /// The phone contact's id as decimal text, or the wxid.
  final String ref;
  final String name;
  final String subtitle;

  /// The "me" person's own WeChat account, which the node adds by itself
  /// (本人账号): it can never be removed.
  final bool auto;
}

/// A contact the picker offers: the same JSON as a link.
typedef ContactCandidate = PersonLink;

/// One "可能是微信里的：" row of GET /people/{key}.
class WechatSuggestion {
  const WechatSuggestion({
    required this.kind,
    required this.ref,
    this.name = '',
    this.nameKind = '',
    this.subtitle = '',
    this.reasons = const [],
  });

  factory WechatSuggestion.fromJson(Map<String, dynamic> j) => WechatSuggestion(
        kind: _str(j, 'kind'),
        ref: _str(j, 'ref'),
        name: _str(j, 'name'),
        nameKind: _str(j, 'name_kind'),
        subtitle: _str(j, 'subtitle'),
        reasons: _strings(j, 'reasons'),
      );

  final String kind; // "wechat"
  final String ref; // the wxid
  final String name;
  final String nameKind; // "remark" | "nick" | "wxid"
  final String subtitle; // "昵称：秀兰" or ''
  final List<String> reasons;

  /// "老妈（备注）  昵称：秀兰", "秀兰（昵称）", or the wxid.
  String get title =>
      name +
      (nameKind == 'remark'
          ? '（备注）'
          : nameKind == 'nick'
              ? '（昵称）'
              : '') +
      (subtitle.isEmpty ? '' : '  $subtitle');
}

/// GET /people/{key}.
class PersonDetail {
  const PersonDetail({
    required this.card,
    this.faces = const [],
    this.faceTotal = 0,
    this.firstAt,
    this.years = const [],
    this.links = const [],
    this.suggestions = const [],
    this.mergedFrom = const [],
    this.wechatSuggestions = const [],
    this.wechatSuggestionsPartial = false,
    this.wechatSameNameMore = 0,
  });

  factory PersonDetail.fromJson(Map<String, dynamic> j) => PersonDetail(
        card: PersonCard.fromJson(j),
        faces: _list(j, 'faces', FaceRef.fromJson),
        faceTotal: _int(j, 'face_total'),
        firstAt: _time(j, 'first_at'),
        years: _list(j, 'years', YearCount.fromJson),
        links: _list(j, 'links', PersonLink.fromJson),
        suggestions: _list(j, 'suggestions', PersonLink.fromJson),
        mergedFrom: _list(j, 'merged_from', PersonCard.fromJson),
        wechatSuggestions:
            _list(j, 'wechat_suggestions', WechatSuggestion.fromJson),
        wechatSuggestionsPartial: _bool(j, 'wechat_suggestions_partial'),
        wechatSameNameMore: _int(j, 'wechat_same_name_more'),
      );

  /// The card; its key is the current one when the asked key was redirected.
  final PersonCard card;

  /// The first page of the person's faces; [faceTotal] counts them all.
  final List<FaceRef> faces;
  final int faceTotal;
  final DateTime? firstAt;
  final List<YearCount> years;
  final List<PersonLink> links;

  /// 可能是：某某 (contact avatars that look like this person).
  final List<PersonLink> suggestions;

  /// People merged into this one, which 分开 can split off again.
  final List<PersonCard> mergedFrom;

  /// 可能是微信里的： (at most 3), shown apart from [suggestions].
  final List<WechatSuggestion> wechatSuggestions;

  /// The timeline is not ready yet: only names and 称呼 were compared.
  final bool wechatSuggestionsPartial;

  /// More contacts with the third suggestion's name and score.
  final int wechatSameNameMore;
}

/// GET /people/{key}/faces: one page of faces and how many there are.
class FacePage {
  const FacePage(this.faces, this.total);

  factory FacePage.fromJson(Map<String, dynamic> j) =>
      FacePage(_list(j, 'faces', FaceRef.fromJson), _int(j, 'total'));

  final List<FaceRef> faces;
  final int total;
}

/// GET /people/contacts: phone contacts and WeChat contacts, each with
/// whether the node can search it at all.
class PeopleContactSearch {
  const PeopleContactSearch({
    this.phoneAvailable = false,
    this.wechatAvailable = false,
    this.phone = const [],
    this.wechat = const [],
  });

  factory PeopleContactSearch.fromJson(Map<String, dynamic> j) {
    final phone = _map(j, 'phone') ?? const <String, dynamic>{};
    final wechat = _map(j, 'wechat') ?? const <String, dynamic>{};
    return PeopleContactSearch(
      phoneAvailable: _bool(phone, 'available'),
      wechatAvailable: _bool(wechat, 'available'),
      phone: _list(phone, 'results', PersonLink.fromJson),
      wechat: _list(wechat, 'results', PersonLink.fromJson),
    );
  }

  final bool phoneAvailable;
  final bool wechatAvailable;
  final List<ContactCandidate> phone;
  final List<ContactCandidate> wechat;
}

/// What a people write answers: the person it ended on and what it did.
class PeopleWrite {
  const PeopleWrite({required this.key, required this.summary});

  factory PeopleWrite.fromJson(Map<String, dynamic> j) =>
      PeopleWrite(key: _str(j, 'key'), summary: _str(j, 'summary'));

  final String key;
  final String summary;
}

/// A people request the node refused ({"error", "message"}), or one that
/// never reached it (code "network").
class PeopleApiException implements Exception {
  const PeopleApiException(this.code, this.message);

  final String code;
  final String message;

  @override
  String toString() => message;
}
