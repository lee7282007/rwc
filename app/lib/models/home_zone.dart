/// The node owner's home time zone, as the node tabulates it.
///
/// The app carries no time zone database, so the node sends its home zone
/// (the `home_time_zone` setting) in its config as a table of
/// `[start, offset]` pairs in Unix seconds. A capture time is shown by
/// looking its instant up in that table: never in the Mac's own zone.
class HomeZone {
  /// The IANA name, e.g. Asia/Shanghai.
  final String name;
  final List<int> _starts;
  final List<int> _offsets;

  HomeZone._(this.name, this._starts, this._offsets);

  /// The product's default home zone, Asia/Shanghai at +08:00, for when the
  /// node has not said.
  static final HomeZone fallback =
      HomeZone._('Asia/Shanghai', const [0], const [8 * 3600]);

  /// The zone in a node config (GET/PUT /api/config), or null when the
  /// config carries no usable table.
  static HomeZone? fromConfig(Map<String, dynamic> config) {
    final name = config['home_time_zone'];
    final table = config['home_time_zone_offsets'];
    if (name is! String || table is! List || table.isEmpty) return null;
    final starts = <int>[];
    final offsets = <int>[];
    for (final entry in table) {
      if (entry is! List ||
          entry.length != 2 ||
          entry[0] is! num ||
          entry[1] is! num) {
        return null;
      }
      starts.add((entry[0] as num).toInt());
      offsets.add((entry[1] as num).toInt());
    }
    return HomeZone._(name, starts, offsets);
  }

  /// The zone's UTC offset at [instant]: that of the last table entry
  /// starting at or before it (the first entry's before the table).
  Duration offsetAt(DateTime instant) {
    final secs = (instant.millisecondsSinceEpoch / 1000).floor();
    var lo = 0, hi = _starts.length - 1, found = 0;
    while (lo <= hi) {
      final mid = (lo + hi) >> 1;
      if (_starts[mid] <= secs) {
        found = mid;
        lo = mid + 1;
      } else {
        hi = mid - 1;
      }
    }
    return Duration(seconds: _offsets[found]);
  }

  /// The zone's clock reading at [instant]: a DateTime whose fields are that
  /// reading, flagged UTC so nothing converts it again.
  DateTime wallClock(DateTime instant) =>
      instant.toUtc().add(offsetAt(instant));
}
