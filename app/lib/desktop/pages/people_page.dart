import 'package:flutter/material.dart';
import 'package:intl/intl.dart';
import 'package:window_manager/window_manager.dart';

import '../../models/home_zone.dart';
import '../../models/person.dart';
import '../../models/photo.dart';
import '../../services/api_service.dart';
import '../../services/person_photos_pager.dart';
import '../photo_time.dart';
import '../../theme/pb_theme.dart';
import '../widgets/people_dialogs.dart';
import '../widgets/people_widgets.dart';
import '../widgets/server_photo_viewer.dart';

const _text = PbColors.text;
const _muted = PbColors.text2;

/// The page's side padding, and the photo grid's tile size and gap (as on
/// 图片).
const double _kSidePadding = 36;
const double _kTileMin = 132;
const double _kTileGap = 6;

const _sectionTitle = TextStyle(
  color: _text,
  fontSize: 18,
  height: 26 / 18,
  fontWeight: FontWeight.w700,
);
const _note = TextStyle(color: _muted, fontSize: 13, height: 18 / 13);

/// The cyan-tinted card of WeChat suggestions: a cyan border and a cyan glow
/// in the top right corner, on the surface.
/// (A gradient paints over a box's color, so the glow is mixed in.)
final BoxDecoration _wechatCard = BoxDecoration(
  gradient: RadialGradient(
    center: Alignment.topRight,
    radius: 1.4,
    colors: [
      Color.alphaBlend(PbColors.cyan.withValues(alpha: 0.12), PbColors.surface),
      PbColors.surface,
    ],
    stops: const [0, 0.6],
  ),
  borderRadius: BorderRadius.circular(PbRadii.card),
  border: Border.all(color: PbColors.cyan.withValues(alpha: 0.25)),
);

/// A pill button 40 high: 是 (amber) and 不是 (outline).
final ButtonStyle _yesPill = FilledButton.styleFrom(
  backgroundColor: PbColors.amber,
  foregroundColor: PbColors.onAmber,
  minimumSize: const Size(56, 40),
  padding: const EdgeInsets.symmetric(horizontal: 18),
  shape: const StadiumBorder(),
  textStyle: const TextStyle(
      fontFamily: PbFonts.text,
      fontFamilyFallback: PbFonts.fallback,
      fontSize: 13,
      fontWeight: FontWeight.w700),
);
final ButtonStyle _noPill = OutlinedButton.styleFrom(
  foregroundColor: PbColors.text,
  side: const BorderSide(color: PbColors.border),
  minimumSize: const Size(56, 40),
  padding: const EdgeInsets.symmetric(horizontal: 18),
  shape: const StadiumBorder(),
  textStyle: const TextStyle(
      fontFamily: PbFonts.text,
      fontFamilyFallback: PbFonts.fallback,
      fontSize: 13,
      fontWeight: FontWeight.w600),
);

/// The detail's action buttons: outline pills 40 high.
final ButtonStyle _actionPill = OutlinedButton.styleFrom(
  foregroundColor: PbColors.text,
  side: const BorderSide(color: PbColors.border),
  minimumSize: const Size(64, 40),
  padding: const EdgeInsets.symmetric(horizontal: 16),
  shape: const StadiumBorder(),
  textStyle: const TextStyle(
      fontFamily: PbFonts.text,
      fontFamilyFallback: PbFonts.fallback,
      fontSize: 13,
      fontWeight: FontWeight.w600),
);

/// A 34 disc of [color]'s tint, with [icon] in [color].
Widget _iconDisc(IconData icon, Color color) => Container(
      width: 34,
      height: 34,
      decoration: BoxDecoration(
        color: color.withValues(alpha: 0.14),
        shape: BoxShape.circle,
      ),
      child: Icon(icon, size: 18, color: color),
    );

/// 19237 → 19,237, the way the settings page writes counts.
String _thousands(int n) {
  final digits = n.toString();
  final b = StringBuffer();
  for (var i = 0; i < digits.length; i++) {
    if (i > 0 && (digits.length - i) % 3 == 0) b.write(',');
    b.write(digits[i]);
  }
  return b.toString();
}

/// Whether two 称呼 lists name the same 称呼, in any order and case.
bool _sameAliases(List<String> a, List<String> b) {
  final x = {for (final s in a) s.toLowerCase()};
  final y = {for (final s in b) s.toLowerCase()};
  return x.length == y.length && x.containsAll(y);
}

/// 人物: everyone the node recognized in the photos (the overview), and one
/// person at a time (the detail) with the edits the node keeps: names and
/// 称呼, "me", merges, faces moved out or split off, hiding, contact links,
/// and 撤销. Everything goes through the node's loopback port.
class PeoplePage extends StatefulWidget {
  const PeoplePage({super.key, required this.api});

  final ApiService api;

  @override
  State<PeoplePage> createState() => _PeoplePageState();
}

class _PeoplePageState extends State<PeoplePage> {
  PeopleOverview? _overview;
  String? _openKey;
  PersonDetail? _detail;
  PersonPhotosPager? _pager;
  List<FaceRef> _faces = [];
  final Set<int> _selectedFaces = {};
  HomeZone? _zone;
  bool _loading = true;
  String? _error;

  /// How many faces the open person has, as the node last said.
  int _faceTotal = 0;
  bool _loadingFaces = false;

  /// The pager whose page is being read, so a reload starts its own.
  PersonPhotosPager? _pagerLoading;

  /// Bumped by every detail load and by leaving the detail, so an answer
  /// that arrives late never shows a person the user has left.
  int _detailSeq = 0;
  final ScrollController _scroll = ScrollController(keepScrollOffset: false);

  @override
  void initState() {
    super.initState();
    widget.api.homeZone().then((zone) {
      if (mounted && zone != null) setState(() => _zone = zone);
    });
    _scroll.addListener(_onScroll);
    _loadOverview();
  }

  @override
  void dispose() {
    _scroll.dispose();
    super.dispose();
  }

  /// Loads the overview; true only when it replaced the one shown. A first
  /// failure fills the page with the error. A later one keeps what is shown
  /// and says why in a notice, unless [quiet]: after a change, whose own
  /// notice must stay up.
  Future<bool> _loadOverview({bool quiet = false}) async {
    try {
      final overview = await widget.api.peopleOverview();
      if (!mounted) return false;
      setState(() {
        _overview = overview;
        _error = null;
        _loading = false;
      });
      return true;
    } catch (e) {
      if (!mounted) return false;
      if (_overview != null) {
        if (!quiet) _toast('$e');
        return false;
      }
      setState(() {
        _error = '$e';
        _loading = false;
      });
      return false;
    }
  }

  /// Reloads the overview and the person shown; [quiet] as for
  /// [_loadOverview].
  Future<void> _refresh({bool quiet = false}) async {
    await _loadOverview(quiet: quiet);
    final key = _openKey;
    if (key != null && mounted) await _loadDetail(key, quiet: quiet);
  }

  Future<void> _openPerson(String key) async {
    setState(() {
      _openKey = key;
      _detail = null;
      _pager = null;
      _faces = [];
      _selectedFaces.clear();
    });
    await _loadDetail(key);
  }

  void _closeDetail() {
    _detailSeq++;
    setState(() {
      _openKey = null;
      _detail = null;
      _pager = null;
      _faces = [];
      _selectedFaces.clear();
    });
  }

  /// Loads, or reloads, the detail of [key]. A person that no longer exists
  /// (an undone split, a group merged away) returns to the overview. Other
  /// failures say why in a notice, unless [quiet].
  Future<void> _loadDetail(String key, {bool quiet = false}) async {
    final seq = ++_detailSeq;
    try {
      final detail = await widget.api.personDetail(key);
      if (!mounted || seq != _detailSeq) return;
      setState(() {
        _openKey = detail.card.key;
        _detail = detail;
        _faces = [...detail.faces];
        _faceTotal = detail.faceTotal;
        _selectedFaces.clear();
        _pager = PersonPhotosPager(widget.api, detail.card.key);
      });
      await _loadMorePhotos();
    } catch (e) {
      if (!mounted || seq != _detailSeq) return;
      final gone = e is PeopleApiException && e.code == 'not_found';
      if (gone || _detail == null) _closeDetail();
      if (!gone && !quiet) _toast('$e');
    }
  }

  Future<void> _loadMorePhotos() async {
    final pager = _pager;
    if (pager == null || !pager.hasMore || identical(_pagerLoading, pager)) {
      return;
    }
    _pagerLoading = pager;
    try {
      await pager.loadMore();
    } catch (_) {
      // Keep what is shown; scrolling asks again.
    }
    if (identical(_pagerLoading, pager)) _pagerLoading = null;
    if (mounted) setState(() {});
  }

  void _onScroll() {
    if (!_scroll.hasClients) return;
    final position = _scroll.position;
    if (position.pixels >= position.maxScrollExtent - 200) _loadMorePhotos();
  }

  Future<void> _moreFaces() async {
    final detail = _detail;
    if (detail == null) return;
    setState(() => _loadingFaces = true);
    try {
      final page =
          await widget.api.personFaces(detail.card.key, offset: _faces.length);
      if (!mounted || !identical(detail, _detail)) return;
      final seen = {for (final f in _faces) f.faceId};
      final added = [
        for (final f in page.faces)
          if (seen.add(f.faceId)) f,
      ];
      setState(() {
        _faces = [..._faces, ...added];
        // Nothing new means the person lost faces meanwhile: stop offering.
        _faceTotal = added.isEmpty ? _faces.length : page.total;
      });
    } catch (e) {
      if (mounted) _toast('$e');
    } finally {
      if (mounted) setState(() => _loadingFaces = false);
    }
  }

  void _toast(String message) {
    ScaffoldMessenger.of(context)
      ..hideCurrentSnackBar()
      ..showSnackBar(SnackBar(content: Text(message)));
  }

  /// What a change did, with 撤销. It goes away after 6 s like any notice
  /// (an action alone would keep it up until tapped).
  void _showUndoable(String summary) {
    ScaffoldMessenger.of(context)
      ..hideCurrentSnackBar()
      ..showSnackBar(SnackBar(
        content: Text(summary),
        action: SnackBarAction(label: '撤销', onPressed: _undo),
        duration: const Duration(seconds: 6),
        persist: false,
      ));
  }

  /// Runs one change, says what it did, and reloads the overview and the
  /// person the change ended on (a merge ends on the person merged into, a
  /// split on the new person). The reloads are quiet: one that fails keeps
  /// the page as it is and leaves the notice with 撤销 up (刷新 tries again
  /// and says why).
  Future<void> _write(Future<PeopleWrite> Function() change) async {
    final PeopleWrite done;
    try {
      done = await change();
    } catch (e) {
      if (mounted) _toast('$e');
      return;
    }
    if (!mounted) return;
    _showUndoable(done.summary);
    await _loadOverview(quiet: true);
    if (mounted && _openKey != null) {
      await _loadDetail(done.key, quiet: true);
    }
  }

  Future<void> _undo() async {
    final String summary;
    try {
      summary = await widget.api.undoPeopleChange();
    } catch (e) {
      if (mounted) _toast('$e');
      return;
    }
    if (!mounted) return;
    _toast(summary);
    // Quiet, as after any change: the notice says what was undone.
    await _refresh(quiet: true);
  }

  Future<void> _answerMe(String key, bool yes) async {
    try {
      await widget.api.answerMePrompt(key, yes);
    } catch (e) {
      if (mounted) _toast('$e');
      return;
    }
    if (!mounted) return;
    // The answer has no summary of its own: offer the overview's undo, but
    // only from an overview loaded after the answer. After a failed reload
    // the overview shown is older, and its undo names another change; the
    // failure's notice says why instead.
    if (!await _loadOverview() || !mounted) return;
    final summary = _overview?.undoSummary;
    if (summary != null && summary.isNotEmpty) _showUndoable(summary);
  }

  /// 起名 sends only what the dialog changed. A merged person shows its
  /// members' names and 称呼 too (contract §6.10.3); sent back unchanged,
  /// they would become the person's own and stay with it after 分开.
  Future<void> _rename(PersonCard card) async {
    final named = await showPersonNameDialog(context,
        name: card.name, aliases: card.aliases);
    if (named == null || !mounted) return;
    final name = named.name == card.name ? null : named.name;
    final aliases =
        _sameAliases(named.aliases, card.aliases) ? null : named.aliases;
    if (name == null && aliases == null) return;
    await _write(
        () => widget.api.updatePerson(card.key, name: name, aliases: aliases));
  }

  Future<void> _link(PersonCard card) async {
    final contact = await showContactPicker(context, widget.api);
    if (contact == null || !mounted) return;
    await _write(
        () => widget.api.linkPerson(card.key, contact.kind, contact.ref));
  }

  Future<void> _merge(PersonCard card) async {
    final overview = _overview;
    if (overview == null) return;
    final into = await showMergePicker(context, widget.api, overview, card.key);
    if (into == null || !mounted) return;
    final ok = await confirmPeopleAction(
      context,
      title: '合并到…',
      message: '把“${card.displayName}”合并到“${into.displayName}”？合并后还可以分开。',
      confirm: '合并',
    );
    if (!ok || !mounted) return;
    await _write(() => widget.api.mergePerson(card.key, into.key));
  }

  Future<void> _unmerge(PersonDetail detail) async {
    final from = await showDialog<PersonCard>(
      context: context,
      builder: (ctx) => SimpleDialog(
        title: const Text('分开…'),
        children: [
          for (final m in detail.mergedFrom)
            SimpleDialogOption(
              onPressed: () => Navigator.of(ctx).pop(m),
              child: Text(m.displayName),
            ),
        ],
      ),
    );
    if (from == null || !mounted) return;
    await _write(() => widget.api.unmergePerson(detail.card.key, from.key));
  }

  void _toggleFace(FaceRef face) {
    setState(() {
      if (!_selectedFaces.remove(face.faceId)) _selectedFaces.add(face.faceId);
    });
  }

  void _openPhoto(int index) {
    final pager = _pager;
    if (pager == null) return;
    Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => ServerPhotoViewer(
        photos: pager.photos,
        initialIndex: index,
        api: widget.api,
        zone: _zone,
      ),
    ));
  }

  /// A capture day in the home zone: 2019年5月2日.
  String _day(DateTime instant) =>
      DateFormat('yyyy年M月d日').format(homeWall(instant, _zone));

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: const BoxDecoration(color: PbColors.bg),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          _header(),
          Expanded(child: _openKey == null ? _overviewBody() : _detailBody()),
        ],
      ),
    );
  }

  Widget _header() {
    final inDetail = _openKey != null;
    final undo = _overview?.undoSummary;
    return Padding(
      padding: const EdgeInsets.fromLTRB(_kSidePadding, 28, _kSidePadding, 22),
      child: SizedBox(
        height: 60,
        child: Row(
          children: [
            if (inDetail) ...[
              _CircleIconButton(
                tooltip: '返回',
                icon: Icons.arrow_back_rounded,
                onPressed: _closeDetail,
              ),
              const SizedBox(width: 14),
            ],
            // Not flexible: the drag area takes the rest, so the actions
            // sit at the right.
            ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 560),
              child: Column(
                mainAxisAlignment: MainAxisAlignment.center,
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    inDetail ? (_detail?.card.displayName ?? '') : '人物',
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: const TextStyle(
                      color: _text,
                      fontSize: 30,
                      height: 38 / 30,
                      letterSpacing: 0.5,
                      fontWeight: FontWeight.w700,
                    ),
                  ),
                  if (!inDetail) ...[
                    const SizedBox(height: 4),
                    const Text('从照片里认出来的人', maxLines: 1, style: _note),
                  ],
                ],
              ),
            ),
            const Expanded(child: DragToMoveArea(child: SizedBox.expand())),
            if (undo != null) ...[
              Tooltip(
                message: undo,
                child: TextButton(
                  key: const ValueKey('people-undo'),
                  onPressed: _undo,
                  style: TextButton.styleFrom(
                    foregroundColor: PbColors.amber,
                    minimumSize: const Size(64, 44),
                    padding: const EdgeInsets.symmetric(horizontal: 18),
                    shape: const StadiumBorder(),
                    textStyle: const TextStyle(
                        fontFamily: PbFonts.text,
                        fontFamilyFallback: PbFonts.fallback,
                        fontSize: 14,
                        fontWeight: FontWeight.w600),
                  ),
                  child: const Text('撤销'),
                ),
              ),
              const SizedBox(width: 10),
            ],
            _CircleIconButton(
              tooltip: '刷新',
              icon: Icons.refresh_rounded,
              onPressed: _refresh,
            ),
          ],
        ),
      ),
    );
  }

  Widget _overviewBody() {
    final overview = _overview;
    if (overview == null) {
      if (_loading) {
        return const Center(child: CircularProgressIndicator(strokeWidth: 2.5));
      }
      return _EmptyState(
        icon: Icons.error_outline_rounded,
        title: '读取人物失败',
        subtitle: _error ?? '',
        action: FilledButton(onPressed: _refresh, child: const Text('重试')),
      );
    }
    final prompt = overview.mePrompt;
    final nobody = overview.people.isEmpty && overview.others.isEmpty;
    final sections = <Widget>[
      if (!overview.enabled) const _Banner('人物识别已关闭，可在设置 → AI 助手里打开'),
      // Switched off, nothing is being recognized: no progress to show.
      if (overview.enabled && !overview.ready)
        Text(
            '正在识别照片里的人（已处理 ${_thousands(overview.done)}/'
            '${_thousands(overview.total)} 张）…',
            style: _note),
      if (prompt != null) _mePrompt(prompt),
      if (overview.unnamedFrequent > 0)
        Text('还有 ${overview.unnamedFrequent} 个常出现的人没起名', style: _note),
      if (overview.wechatSuggestionPeople > 0 &&
          overview.wechatSuggestionFirst.isNotEmpty)
        _wechatOverviewCard(overview),
      if (nobody && overview.ready)
        const _EmptyState(
          icon: Icons.people_alt_outlined,
          title: '还没有认出人物',
          subtitle: '照片里有清楚的正脸后，这里会出现常见的人',
        ),
      if (overview.people.isNotEmpty)
        PeopleSection(
          key: const ValueKey('people-grid'),
          api: widget.api,
          cards: overview.people,
          onOpen: (card) => _openPerson(card.key),
        ),
      if (overview.others.isNotEmpty)
        _Collapsed(
          title: '其他人（${overview.othersTotal}）',
          child: PeopleSection(
            api: widget.api,
            cards: overview.others,
            onOpen: (card) => _openPerson(card.key),
          ),
        ),
      if (overview.hidden.isNotEmpty)
        _Collapsed(
          title: '已隐藏（${overview.hidden.length}）',
          child: PeopleSection(
            api: widget.api,
            cards: overview.hidden,
            onOpen: (card) => _openPerson(card.key),
          ),
        ),
    ];
    return ListView(
      padding: const EdgeInsets.fromLTRB(_kSidePadding, 0, _kSidePadding, 48),
      children: [
        for (final s in sections)
          Padding(padding: const EdgeInsets.only(bottom: 20), child: s),
      ],
    );
  }

  /// 有 N 个人可能对得上微信联系人, as the cyan card; a tap opens the first
  /// of them.
  Widget _wechatOverviewCard(PeopleOverview overview) {
    final radius = BorderRadius.circular(PbRadii.card);
    return Material(
      type: MaterialType.transparency,
      child: InkWell(
        key: const ValueKey('wechat-suggestion-people'),
        onTap: () => _openPerson(overview.wechatSuggestionFirst),
        borderRadius: radius,
        child: Ink(
          padding: const EdgeInsets.all(18),
          decoration: _wechatCard,
          child: Row(
            children: [
              _iconDisc(Icons.chat_bubble_outline_rounded, PbColors.cyan),
              const SizedBox(width: 12),
              Expanded(
                child: Text('有 ${overview.wechatSuggestionPeople} 个人可能对得上微信联系人',
                    style: const TextStyle(
                        color: _text,
                        fontSize: 16,
                        height: 22 / 16,
                        fontWeight: FontWeight.w700)),
              ),
              const Icon(Icons.chevron_right_rounded,
                  color: PbColors.cyan, size: 22),
            ],
          ),
        ),
      ),
    );
  }

  Widget _mePrompt(MePrompt prompt) {
    return Container(
      key: const ValueKey('people-me-prompt'),
      padding: const EdgeInsets.all(18),
      decoration: BoxDecoration(
        color: PbColors.surface,
        borderRadius: BorderRadius.circular(PbRadii.card),
        border: Border.all(color: PbColors.amberTintBorder),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              _iconDisc(Icons.person_outline_rounded, PbColors.amber),
              const SizedBox(width: 10),
              const Text('这是你吗？',
                  style: TextStyle(
                      color: _text,
                      fontSize: 16,
                      height: 22 / 16,
                      fontWeight: FontWeight.w700)),
            ],
          ),
          const SizedBox(height: 14),
          Wrap(
            spacing: 10,
            runSpacing: 10,
            children: [
              for (final face in prompt.faces.take(5))
                FaceCrop(api: widget.api, face: face, size: 64),
            ],
          ),
          const SizedBox(height: 14),
          Row(
            children: [
              FilledButton(
                onPressed: () => _answerMe(prompt.key, true),
                style: _yesPill,
                child: const Text('是我'),
              ),
              const SizedBox(width: 8),
              OutlinedButton(
                onPressed: () => _answerMe(prompt.key, false),
                style: _noPill,
                child: const Text('不是'),
              ),
            ],
          ),
        ],
      ),
    );
  }

  Widget _detailBody() {
    final detail = _detail;
    if (detail == null) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2.5));
    }
    final card = detail.card;
    final pager = _pager;
    final photos = pager?.photos ?? const <Photo>[];
    return Column(
      key: const ValueKey('person-detail'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Expanded(
          child: LayoutBuilder(builder: (context, constraints) {
            // As on 图片: as many columns as fit tiles of at least
            // _kTileMin, which then stretch to fill the row.
            final width = constraints.maxWidth - 2 * _kSidePadding;
            final columns = ((width + _kTileGap) / (_kTileMin + _kTileGap))
                .floor()
                .clamp(1, 99);
            return CustomScrollView(
              // A different person starts at the top.
              key: ValueKey(card.key),
              controller: _scroll,
              slivers: [
                SliverPadding(
                  padding: const EdgeInsets.fromLTRB(
                      _kSidePadding, 0, _kSidePadding, 0),
                  sliver: SliverToBoxAdapter(child: _detailTop(detail)),
                ),
                SliverPadding(
                  padding: const EdgeInsets.fromLTRB(
                      _kSidePadding, 12, _kSidePadding, 48),
                  sliver: SliverGrid(
                    gridDelegate: SliverGridDelegateWithFixedCrossAxisCount(
                      crossAxisCount: columns,
                      mainAxisSpacing: _kTileGap,
                      crossAxisSpacing: _kTileGap,
                    ),
                    delegate: SliverChildBuilderDelegate(
                      (ctx, i) => _PhotoTile(
                        api: widget.api,
                        photo: photos[i],
                        onTap: () => _openPhoto(i),
                      ),
                      childCount: photos.length,
                    ),
                  ),
                ),
                if (pager != null && !pager.hasMore && photos.isEmpty)
                  const SliverPadding(
                    padding: EdgeInsets.fromLTRB(
                        _kSidePadding, 0, _kSidePadding, 24),
                    sliver: SliverToBoxAdapter(
                      child: Text('还没有照片', style: _note),
                    ),
                  ),
              ],
            );
          }),
        ),
        if (_selectedFaces.isNotEmpty) _selectionBar(card),
      ],
    );
  }

  Widget _detailTop(PersonDetail detail) {
    final card = detail.card;
    final firstAt = detail.firstAt;
    final lastAt = card.lastAt;
    final info = [
      if (card.aliases.isNotEmpty) '称呼：${card.aliases.join('、')}',
      '照片 ${card.photoCount} 张',
      if (firstAt != null) '第一次出现 ${_day(firstAt)}',
      if (lastAt != null) '最近 ${_day(lastAt)}',
    ].join('   ');
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(info, style: _note),
        if (detail.suggestions.isNotEmpty) ...[
          const SizedBox(height: 14),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              for (final s in detail.suggestions)
                _Suggestion(
                  name: s.name,
                  onLink: () => _write(
                      () => widget.api.linkPerson(card.key, s.kind, s.ref)),
                ),
            ],
          ),
        ],
        if (detail.wechatSuggestions.isNotEmpty) ...[
          const SizedBox(height: 18),
          _wechatSuggestions(detail),
        ],
        const SizedBox(height: 18),
        Wrap(
          spacing: 8,
          runSpacing: 8,
          children: [
            OutlinedButton(
                onPressed: () => _rename(card),
                style: _actionPill,
                child: const Text('起名')),
            OutlinedButton(
                onPressed: () => _link(card),
                style: _actionPill,
                child: const Text('对上联系人')),
            OutlinedButton(
                onPressed: () => _merge(card),
                style: _actionPill,
                child: const Text('合并到…')),
            OutlinedButton(
              onPressed: () => _write(
                  () => widget.api.updatePerson(card.key, isMe: !card.isMe)),
              style: _actionPill,
              child: Text(card.isMe ? '取消“我”' : '设为我'),
            ),
            OutlinedButton(
              onPressed: () => _write(() =>
                  widget.api.updatePerson(card.key, hidden: !card.hidden)),
              style: _actionPill,
              child: Text(card.hidden ? '取消隐藏' : '隐藏'),
            ),
            if (detail.mergedFrom.isNotEmpty)
              OutlinedButton(
                  onPressed: () => _unmerge(detail),
                  style: _actionPill,
                  child: const Text('分开…')),
          ],
        ),
        if (detail.links.isNotEmpty) ...[
          const SizedBox(height: 12),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              for (final l in detail.links)
                // "Me"'s own WeChat account, added by the node: no 取消对上.
                if (l.auto)
                  const Chip(label: Text('微信：本人账号（自动）'))
                else
                  InputChip(
                    label: Text(
                        '${l.kind == 'wechat' ? '微信' : '通讯录'}：${l.name.isEmpty ? '（名字未知）' : l.name}'),
                    onDeleted: () => _write(
                        () => widget.api.unlinkPerson(card.key, l.kind, l.ref)),
                    deleteButtonTooltipMessage: '取消对上',
                  ),
            ],
          ),
        ],
        const SizedBox(height: 26),
        const Text('脸', style: _sectionTitle),
        const SizedBox(height: 4),
        const Text('点选脸后，可以把它们移出这个人物，或移到新人物',
            style: TextStyle(color: _muted, fontSize: 12.5)),
        const SizedBox(height: 12),
        Wrap(
          spacing: 8,
          runSpacing: 8,
          children: [
            for (final face in _faces)
              _FaceTile(
                key: ValueKey('face-${face.faceId}'),
                api: widget.api,
                face: face,
                selected: _selectedFaces.contains(face.faceId),
                onTap: () => _toggleFace(face),
              ),
          ],
        ),
        if (_faces.length < _faceTotal) ...[
          const SizedBox(height: 8),
          TextButton(
            key: const ValueKey('people-more-faces'),
            onPressed: _loadingFaces ? null : _moreFaces,
            child: Text('显示更多脸（${_faces.length}/$_faceTotal）'),
          ),
        ],
        const SizedBox(height: 26),
        const Text('照片', style: _sectionTitle),
      ],
    );
  }

  /// 可能是微信里的：, one row per contact the node suggests, each with its
  /// reasons and 是 (link it) or 不是 (never suggest it again). Both are
  /// changes 撤销 can undo.
  Widget _wechatSuggestions(PersonDetail detail) {
    final card = detail.card;
    const note = TextStyle(color: _muted, fontSize: 12, height: 17 / 12);
    return Container(
      key: const ValueKey('wechat-suggestions'),
      padding: const EdgeInsets.all(18),
      decoration: _wechatCard,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              _iconDisc(Icons.chat_bubble_outline_rounded, PbColors.cyan),
              const SizedBox(width: 10),
              const Text('可能是微信里的：',
                  style: TextStyle(
                      color: _text,
                      fontSize: 16,
                      height: 22 / 16,
                      fontWeight: FontWeight.w700)),
            ],
          ),
          for (final s in detail.wechatSuggestions) ...[
            const SizedBox(height: 8),
            Container(
              padding: const EdgeInsets.fromLTRB(12, 10, 10, 10),
              decoration: BoxDecoration(
                color: PbColors.surface2,
                borderRadius: BorderRadius.circular(PbRadii.row),
              ),
              child: Row(
                children: [
                  Container(
                    width: 40,
                    height: 40,
                    decoration: BoxDecoration(
                      color: PbColors.cyan.withValues(alpha: 0.14),
                      shape: BoxShape.circle,
                    ),
                    child: const Icon(Icons.person_rounded,
                        size: 20, color: PbColors.cyan),
                  ),
                  const SizedBox(width: 12),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(s.title,
                            style: const TextStyle(
                                color: _text,
                                fontSize: 14,
                                height: 20 / 14,
                                fontWeight: FontWeight.w600)),
                        const SizedBox(height: 2),
                        Text(s.reasons.join('；'), style: note),
                      ],
                    ),
                  ),
                  const SizedBox(width: 12),
                  FilledButton(
                    key: ValueKey('wechat-yes-${s.ref}'),
                    onPressed: () => _write(
                        () => widget.api.linkPerson(card.key, s.kind, s.ref)),
                    style: _yesPill,
                    child: const Text('是'),
                  ),
                  const SizedBox(width: 8),
                  OutlinedButton(
                    key: ValueKey('wechat-no-${s.ref}'),
                    onPressed: () => _write(
                        () => widget.api.rejectLink(card.key, s.kind, s.ref)),
                    style: _noPill,
                    child: const Text('不是'),
                  ),
                ],
              ),
            ),
          ],
          if (detail.wechatSameNameMore > 0) ...[
            const SizedBox(height: 10),
            Text('还有 ${detail.wechatSameNameMore} 个同名的微信联系人，可以在“对上联系人”里搜',
                style: note),
          ],
          if (detail.wechatSuggestionsPartial) ...[
            const SizedBox(height: 6),
            const Text('时间线整理完以后，照片和聊天时间两种线索才会算进来', style: note),
          ],
        ],
      ),
    );
  }

  Widget _selectionBar(PersonCard card) {
    final faces = [
      for (final f in _faces)
        if (_selectedFaces.contains(f.faceId)) f,
    ];
    return Container(
      padding: const EdgeInsets.fromLTRB(_kSidePadding, 12, _kSidePadding, 12),
      decoration: const BoxDecoration(
        color: PbColors.surface,
        border: Border(top: BorderSide(color: PbColors.hairline)),
      ),
      child: Row(
        children: [
          Text('已选 ${faces.length} 张脸',
              style: const TextStyle(
                  color: _text, fontSize: 14, fontWeight: FontWeight.w600)),
          const Spacer(),
          TextButton(
            onPressed: () => setState(_selectedFaces.clear),
            child: const Text('取消选择'),
          ),
          const SizedBox(width: 8),
          OutlinedButton(
            onPressed: () =>
                _write(() => widget.api.removeFaces(card.key, faces)),
            style: _actionPill,
            child: const Text('不是这个人'),
          ),
          const SizedBox(width: 8),
          FilledButton(
            onPressed: () =>
                _write(() => widget.api.splitFaces(card.key, faces)),
            style: _yesPill,
            child: const Text('移到新人物'),
          ),
        ],
      ),
    );
  }
}

/// A 44×44 circle on the surface, as in the 图片 toolbar.
class _CircleIconButton extends StatelessWidget {
  const _CircleIconButton({
    required this.icon,
    required this.tooltip,
    required this.onPressed,
  });

  final IconData icon;
  final String tooltip;
  final VoidCallback onPressed;

  @override
  Widget build(BuildContext context) {
    return IconButton(
      tooltip: tooltip,
      onPressed: onPressed,
      icon: Icon(icon, size: 20),
      style: IconButton.styleFrom(
        foregroundColor: _text,
        backgroundColor: PbColors.surface,
        fixedSize: const Size(44, 44),
        side: const BorderSide(color: PbColors.hairline),
      ),
    );
  }
}

/// A section that starts collapsed (其他人, 已隐藏); its tiles are built
/// only once it is opened.
class _Collapsed extends StatelessWidget {
  const _Collapsed({required this.title, required this.child});

  final String title;
  final Widget child;

  @override
  Widget build(BuildContext context) {
    return ExpansionTile(
      title: Text(title, style: _sectionTitle),
      initiallyExpanded: false,
      tilePadding: EdgeInsets.zero,
      childrenPadding: const EdgeInsets.only(top: 4, bottom: 8),
      expandedAlignment: Alignment.topLeft,
      iconColor: PbColors.text2,
      collapsedIconColor: PbColors.text2,
      textColor: _text,
      collapsedTextColor: _text,
      shape: const Border(),
      collapsedShape: const Border(),
      children: [child],
    );
  }
}

class _Banner extends StatelessWidget {
  const _Banner(this.text);

  final String text;

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 12),
      decoration: BoxDecoration(
        color: PbColors.amberTint,
        borderRadius: BorderRadius.circular(PbRadii.row),
        border: Border.all(color: PbColors.amberTintBorder),
      ),
      child: Row(
        children: [
          const Icon(Icons.info_outline_rounded,
              color: PbColors.amber, size: 18),
          const SizedBox(width: 10),
          Expanded(
              child: Text(text,
                  style: const TextStyle(color: _text, fontSize: 13))),
        ],
      ),
    );
  }
}

class _Suggestion extends StatelessWidget {
  const _Suggestion({required this.name, required this.onLink});

  final String name;
  final VoidCallback onLink;

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.only(left: 14, right: 4),
      decoration: BoxDecoration(
        color: PbColors.surface2,
        borderRadius: BorderRadius.circular(22),
        border: Border.all(color: PbColors.hairline),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Text('可能是：$name', style: const TextStyle(color: _text, fontSize: 13)),
          TextButton(
            onPressed: onLink,
            style: TextButton.styleFrom(foregroundColor: PbColors.amber),
            child: const Text('对上'),
          ),
        ],
      ),
    );
  }
}

/// A face of the open person; a tap selects it (amber, with a check).
class _FaceTile extends StatelessWidget {
  const _FaceTile({
    super.key,
    required this.api,
    required this.face,
    required this.selected,
    required this.onTap,
  });

  final ApiService api;
  final FaceRef face;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final radius = BorderRadius.circular(PbRadii.thumb);
    return GestureDetector(
      onTap: onTap,
      child: SizedBox(
        width: 72,
        height: 72,
        child: Stack(
          children: [
            FaceCrop(api: api, face: face, size: 72, circle: false),
            if (selected)
              Positioned.fill(
                child: Container(
                  decoration: BoxDecoration(
                    color: PbColors.amber.withValues(alpha: 0.25),
                    borderRadius: radius,
                    border: Border.all(color: PbColors.amber, width: 2),
                  ),
                  alignment: Alignment.topRight,
                  padding: const EdgeInsets.all(3),
                  child: const Icon(Icons.check_circle_rounded,
                      color: PbColors.amber, size: 22),
                ),
              )
            else
              Positioned(
                top: 5,
                right: 5,
                child: Container(
                  width: 18,
                  height: 18,
                  decoration: BoxDecoration(
                    color: PbColors.overlay,
                    shape: BoxShape.circle,
                    border: Border.all(color: PbColors.text, width: 1.5),
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

class _PhotoTile extends StatelessWidget {
  const _PhotoTile({
    required this.api,
    required this.photo,
    required this.onTap,
  });

  final ApiService api;
  final Photo photo;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    return GestureDetector(
      onTap: onTap,
      child: ClipRRect(
        borderRadius: BorderRadius.circular(PbRadii.thumb),
        child: Stack(
          fit: StackFit.expand,
          children: [
            const ColoredBox(color: PbColors.surface),
            Image.network(
              api.thumbUrl(photo.id, 'small'),
              headers: api.mediaHeaders,
              fit: BoxFit.cover,
              errorBuilder: (_, __, ___) => const ColoredBox(
                color: PbColors.surface2,
                child: Icon(Icons.image_not_supported_outlined,
                    color: PbColors.text3),
              ),
            ),
            if (photo.isVideo)
              Positioned(
                left: 6,
                bottom: 6,
                child: Container(
                  height: 20,
                  padding: const EdgeInsets.symmetric(horizontal: 4),
                  decoration: BoxDecoration(
                    color: PbColors.overlay,
                    borderRadius: BorderRadius.circular(10),
                  ),
                  child: const Icon(Icons.play_arrow_rounded,
                      color: PbColors.text, size: 13),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

class _EmptyState extends StatelessWidget {
  const _EmptyState({
    required this.icon,
    required this.title,
    required this.subtitle,
    this.action,
  });

  final IconData icon;
  final String title;
  final String subtitle;
  final Widget? action;

  @override
  Widget build(BuildContext context) {
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 48),
      child: Center(
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 420),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(icon, size: 62, color: PbColors.text3),
              const SizedBox(height: 14),
              Text(title,
                  style: const TextStyle(
                      fontSize: 18,
                      height: 26 / 18,
                      fontWeight: FontWeight.w700,
                      color: _text)),
              const SizedBox(height: 6),
              Text(subtitle,
                  textAlign: TextAlign.center,
                  style: const TextStyle(fontSize: 13, color: _muted)),
              if (action != null) ...[
                const SizedBox(height: 18),
                action!,
              ],
            ],
          ),
        ),
      ),
    );
  }
}
