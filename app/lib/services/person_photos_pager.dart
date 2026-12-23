import '../models/photo.dart';
import 'api_service.dart';

/// Reads the photos a person is in a page at a time, newest first, the way
/// `TimelinePager` reads the timeline.
///
/// The node orders them by (time, id). Each page after the first resumes
/// right after the last photo loaded, its time and its id, so a burst that
/// straddles a page boundary loses nothing. A photo already loaded is
/// dropped, and a page with nothing new ends the reading.
class PersonPhotosPager {
  PersonPhotosPager(this._api, this.key, {this.pageSize = 100});

  final ApiService _api;

  /// The person or group (`p-<uuid>` or `g-<n>`).
  final String key;
  final int pageSize;

  /// Everything loaded so far, newest first, each photo once.
  final List<Photo> photos = [];
  final Set<String> _loaded = {};

  /// How many photos the person is in, as the node last reported it.
  int total = 0;

  bool _hasMore = true;

  /// Whether another page may follow. False after a short page or a page
  /// that added nothing.
  bool get hasMore => _hasMore;

  /// Loads the next page and returns the photos it added; none once at the
  /// end, without asking the node.
  Future<List<Photo>> loadMore() async {
    if (!_hasMore) return const [];
    final last = photos.isEmpty ? null : photos.last;
    final page = await _api.personPhotos(
      key,
      before: last?.displayDate,
      beforeId: last?.id,
      limit: pageSize,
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
