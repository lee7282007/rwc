import '../models/photo.dart';
import 'api_service.dart';

/// Reads the node's photo timeline a page at a time, newest first.
///
/// The node orders the timeline by (time, id). Each page after the first
/// asks to resume right after the last photo loaded — its time and its id —
/// so a page that ends inside a second holding several photos (a burst, a
/// Live Photo pair, a folder import) does not lose the rest of that second.
///
/// A node that predates before_id pages on the time alone. It can hand back
/// photos already loaded; they are dropped, and a page with nothing new ends
/// the reading rather than fetching the same page forever.
class TimelinePager {
  TimelinePager(this._api,
      {required this.pageSize,
      this.scope,
      this.deviceId,
      this.viewAll = false,
      this.includeShared = false});

  final ApiService _api;
  final int pageSize;
  final String? scope;
  final String? deviceId;

  /// Every user's photos rather than this account's own (全部用户).
  final bool viewAll;

  /// This account's photos plus those shared with it (「显示共享给我的照片」).
  final bool includeShared;

  /// Everything loaded so far, newest first, each photo once.
  final List<Photo> photos = [];
  final Set<String> _loaded = {};

  /// Size of the whole view, as the node last reported it.
  int total = 0;

  bool _hasMore = true;

  /// Whether another page may follow. False after a short page (the end of
  /// the timeline) or a page that added nothing.
  bool get hasMore => _hasMore;

  /// Loads the next page and returns the photos it added; none once at the
  /// end, without asking the node.
  Future<List<Photo>> loadMore() async {
    if (!_hasMore) return const [];
    final last = photos.isEmpty ? null : photos.last;
    final page = await _api.getPhotoPage(
      before: last?.displayDate,
      beforeId: last?.id,
      limit: pageSize,
      scope: scope,
      deviceId: deviceId,
      viewAll: viewAll,
      includeShared: includeShared,
    );
    total = page.total;
    final added = [
      for (final p in page.photos)
        if (_loaded.add(p.id)) p,
    ];
    photos.addAll(added);
    if (page.photos.length < pageSize || added.isEmpty) _hasMore = false;
    return added;
  }
}
