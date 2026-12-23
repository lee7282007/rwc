import 'dart:async';
import 'package:flutter/material.dart';
import 'package:intl/intl.dart';
import 'package:window_manager/window_manager.dart';
import '../../models/home_zone.dart';
import '../../models/photo.dart';
import '../../services/api_service.dart';
import '../../services/connection_service.dart';
import '../../services/members_service.dart';
import '../../services/shared_photos_pref.dart';
import '../../services/timeline_pager.dart';
import '../photo_time.dart';
import '../../theme/pb_theme.dart';
import '../../widgets/album_sharing.dart';
import '../widgets/server_photo_viewer.dart';

class PhotosPage extends StatefulWidget {
  final ApiService api;
  const PhotosPage({super.key, required this.api});

  @override
  State<PhotosPage> createState() => _PhotosPageState();
}

class _PhotosPageState extends State<PhotosPage> {
  // The loaded timeline, and where the next page starts.
  late TimelinePager _pager = _newPager();
  List<Photo> get _photos => _pager.photos;
  bool _loading = true;
  bool _loadingMore = false;
  String? _error;
  final ScrollController _scrollController = ScrollController();

  List<Map<String, dynamic>> _devices = [];
  String? _filterDeviceId;

  /// 全部用户: every user's photos (the node's 管理视图) rather than the
  /// owner's own. Offered only once the registry shows other users.
  bool _viewAll = false;
  bool _hasOtherUsers = false;

  /// 「显示共享给我的照片」, from 设置. On until read otherwise.
  bool _includeShared = true;
  // Library size for the current view, from the server. The loaded list only
  // holds one page, so its length is not the count to show.
  int _total = 0;
  Timer? _autoRefreshTimer;

  /// The node's home zone: days and times show there, not in the Mac's zone.
  HomeZone? _zone;

  @override
  void initState() {
    super.initState();
    widget.api.homeZone().then((zone) {
      if (mounted && zone != null) setState(() => _zone = zone);
    });
    _loadDevices();
    _loadPhotos();
    _loadMembers();
    SharedPhotosPref.load().then((on) {
      if (!mounted || on == _includeShared) return;
      setState(() {
        _includeShared = on;
        _pager = _newPager();
        _total = 0;
      });
      _loadPhotos();
    });
    _scrollController.addListener(_onScroll);
    _autoRefreshTimer = Timer.periodic(const Duration(seconds: 30), (_) {
      _silentRefresh();
    });
  }

  @override
  void dispose() {
    _autoRefreshTimer?.cancel();
    _scrollController.dispose();
    super.dispose();
  }

  TimelinePager _newPager() => TimelinePager(widget.api,
      pageSize: 100,
      scope: 'all',
      deviceId: _filterDeviceId,
      viewAll: _viewAll,
      includeShared: _includeShared && !_viewAll);

  /// Shows the 全部用户 switch when this node has other users: its owner and at
  /// least one member, as the registry lists them. Without one there is
  /// nothing else to see, so the switch stays away.
  Future<void> _loadMembers() async {
    try {
      final config = await widget.api.getConfig();
      final nodeId = config['node_id'] as String? ?? '';
      if (nodeId.isEmpty) return;
      final members = MembersService(
          registryUrl: await ConnectionService().getRegistryUrl());
      final roster = await members.roster(nodeId);
      if (mounted && roster.hasOtherUsers) {
        setState(() => _hasOtherUsers = true);
      }
    } catch (_) {
      // no 全部用户 switch is the safe default.
    }
  }

  Future<void> _silentRefresh() async {
    if (_loading || _loadingMore) return;
    try {
      final pager = _newPager();
      await pager.loadMore();
      if (mounted) {
        setState(() {
          _pager = pager;
          _total = pager.total;
        });
      }
    } catch (_) {}
  }

  void _onScroll() {
    if (_scrollController.position.pixels >=
        _scrollController.position.maxScrollExtent - 200) {
      _loadMore();
    }
  }

  Future<void> _loadDevices() async {
    try {
      final devices = await widget.api.getDevices();
      if (mounted) setState(() => _devices = devices);
    } catch (_) {}
  }

  Future<void> _loadPhotos() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final pager = _newPager();
      await pager.loadMore();
      setState(() {
        _pager = pager;
        _total = pager.total;
        _loading = false;
      });
    } catch (e) {
      setState(() {
        _error = e.toString();
        _loading = false;
      });
    }
  }

  Future<void> _loadMore() async {
    if (_loadingMore || _photos.isEmpty || !_pager.hasMore) return;
    _loadingMore = true;
    try {
      final pager = _pager;
      final more = await pager.loadMore();
      // A refresh or a device switch may have replaced the pager meanwhile.
      if (more.isNotEmpty && mounted && identical(pager, _pager)) {
        setState(() {});
      }
    } catch (_) {}
    _loadingMore = false;
  }

  // The device filter is applied server-side (see _loadPhotos), so whatever is
  // loaded already matches the selection.
  List<Photo> get _filteredPhotos => _photos;

  List<PhotoDayGroup> _groupByDate() =>
      groupPhotosByDay(_filteredPhotos, _zone);

  void _openPhoto(int globalIndex) {
    final filtered = _filteredPhotos;
    Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => ServerPhotoViewer(
        photos: filtered,
        initialIndex: globalIndex,
        api: widget.api,
        zone: _zone,
      ),
    ));
  }

  static const _weekdays = ['周一', '周二', '周三', '周四', '周五', '周六', '周日'];

  /// A day section's labels: the date in bold, and beside it 今天/昨天 or
  /// the weekday.
  (String, String) _dayLabels(DateTime day) {
    final now = DateTime.now();
    final heading = dayHeading(day, now, _zone);
    if (heading != '今天' && heading != '昨天') {
      return (heading, _weekdays[day.weekday - 1]);
    }
    final sameYear = day.year == photoDay(now, _zone).year;
    final date = DateFormat(sameYear ? 'M月d日' : 'yyyy年M月d日').format(day);
    return (date, heading);
  }

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: const BoxDecoration(color: PbColors.bg),
      child: Column(
        children: [
          _PhotosToolbar(
            photoCount: _total,
            title: '图片',
            devices: _devices,
            selectedDeviceId: _filterDeviceId,
            onDeviceChanged: (v) {
              if (v == _filterDeviceId) return;
              setState(() {
                _filterDeviceId = v;
                _pager = _newPager();
                _total = 0;
              });
              // The server does the filtering, so a new selection needs a fresh
              // fetch — the loaded page only holds the newest photos.
              _loadPhotos();
            },
            onRefresh: _loadPhotos,
            showAllUsers: _hasOtherUsers,
            viewAll: _viewAll,
            onViewAllChanged: (v) {
              setState(() {
                _viewAll = v;
                _pager = _newPager();
                _total = 0;
              });
              _loadPhotos();
            },
          ),
          Expanded(child: _buildContent()),
        ],
      ),
    );
  }

  Widget _buildContent() {
    if (_loading) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2.5));
    }
    if (_error != null) {
      return _EmptyState(
        icon: Icons.error_outline_rounded,
        title: '图片加载失败',
        subtitle: _error!,
        action: FilledButton(onPressed: _loadPhotos, child: const Text('重试')),
      );
    }
    if (_photos.isEmpty) {
      return const _EmptyState(
        icon: Icons.photo_library_outlined,
        title: '暂无图片',
        subtitle: '用手机连接后，备份的图片会显示在这里',
      );
    }

    final filtered = _filteredPhotos;
    final groups = _groupByDate();
    return LayoutBuilder(builder: (context, constraints) {
      // As many columns as fit tiles of at least _kTileMin, which then
      // stretch to fill the row.
      final width = constraints.maxWidth - 2 * _kSidePadding;
      final columns =
          ((width + _kTileGap) / (_kTileMin + _kTileGap)).floor().clamp(1, 99);
      return RefreshIndicator(
        onRefresh: _loadPhotos,
        child: CustomScrollView(
          controller: _scrollController,
          slivers: [
            for (final (i, g) in groups.indexed) ...[
              SliverToBoxAdapter(
                child: Padding(
                  padding: EdgeInsets.fromLTRB(
                      _kSidePadding, i == 0 ? 4 : 22, _kSidePadding, 12),
                  child: _DayHeading(
                    labels: _dayLabels(g.day),
                    count: g.photos.length,
                  ),
                ),
              ),
              SliverPadding(
                padding: const EdgeInsets.symmetric(horizontal: _kSidePadding),
                sliver: SliverGrid(
                  gridDelegate: SliverGridDelegateWithFixedCrossAxisCount(
                    crossAxisCount: columns,
                    mainAxisSpacing: _kTileGap,
                    crossAxisSpacing: _kTileGap,
                  ),
                  delegate: SliverChildBuilderDelegate((ctx, i) {
                    final photo = g.photos[i];
                    final globalIdx = filtered.indexOf(photo);
                    return _PhotoTile(
                      photo: photo,
                      api: widget.api,
                      onTap: () => _openPhoto(globalIdx),
                    );
                  }, childCount: g.photos.length),
                ),
              ),
            ],
            const SliverToBoxAdapter(child: SizedBox(height: 48)),
          ],
        ),
      );
    });
  }
}

/// The page's side padding, and the photo grid's tile size and gap.
const double _kSidePadding = 36;
const double _kTileMin = 132;
const double _kTileGap = 6;

class _DayHeading extends StatelessWidget {
  /// The date, and 今天/昨天 or the weekday.
  final (String, String) labels;
  final int count;

  const _DayHeading({required this.labels, required this.count});

  @override
  Widget build(BuildContext context) {
    final (date, aside) = labels;
    return Row(
      crossAxisAlignment: CrossAxisAlignment.baseline,
      textBaseline: TextBaseline.alphabetic,
      children: [
        Text(
          date,
          style: const TextStyle(
            color: PbColors.text,
            fontSize: 18,
            height: 26 / 18,
            fontWeight: FontWeight.w700,
          ),
        ),
        const SizedBox(width: 10),
        Text(aside,
            style: const TextStyle(color: PbColors.text3, fontSize: 13)),
        const Spacer(),
        Text(
          '$count 项',
          style: const TextStyle(
            color: PbColors.text3,
            fontFamily: PbFonts.mono,
            fontFamilyFallback: PbFonts.monoFallback,
            fontSize: 12,
          ),
        ),
      ],
    );
  }
}

class _PhotosToolbar extends StatelessWidget {
  final int photoCount;
  final String title;
  final List<Map<String, dynamic>> devices;
  final String? selectedDeviceId;
  final ValueChanged<String?> onDeviceChanged;
  final VoidCallback onRefresh;
  final bool showAllUsers;
  final bool viewAll;
  final ValueChanged<bool> onViewAllChanged;

  const _PhotosToolbar({
    required this.photoCount,
    required this.title,
    required this.devices,
    required this.selectedDeviceId,
    required this.onDeviceChanged,
    required this.onRefresh,
    this.showAllUsers = false,
    this.viewAll = false,
    required this.onViewAllChanged,
  });

  // The dropdown sets this as its whole text style, so it names the
  // Chinese fallback itself.
  static const _menuText = TextStyle(
    color: PbColors.text,
    fontSize: 13,
    fontFamilyFallback: PbFonts.fallback,
  );

  @override
  Widget build(BuildContext context) {
    return LayoutBuilder(builder: (context, constraints) {
      final compact = constraints.maxWidth < 760;
      return Padding(
        padding:
            const EdgeInsets.fromLTRB(_kSidePadding, 28, _kSidePadding, 18),
        child: SizedBox(
          height: 60,
          child: Row(
            children: [
              SizedBox(
                width: compact ? 140 : 190,
                child: Column(
                  mainAxisAlignment: MainAxisAlignment.center,
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      title,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                        color: PbColors.text,
                        fontSize: 30,
                        height: 38 / 30,
                        letterSpacing: 0.5,
                        fontWeight: FontWeight.w700,
                      ),
                    ),
                    const SizedBox(height: 4),
                    Text(
                      '${NumberFormat('#,##0').format(photoCount)} 张图片'
                      '${viewAll ? ' · 全部用户' : ''}',
                      maxLines: 1,
                      style: const TextStyle(
                        color: PbColors.text2,
                        fontSize: 13,
                        height: 18 / 13,
                      ),
                    ),
                  ],
                ),
              ),
              const Expanded(child: DragToMoveArea(child: SizedBox.expand())),
              if (showAllUsers)
                Tooltip(
                  message: viewAll ? '只看我的照片' : '看所有用户的照片，方便管理空间',
                  child: GestureDetector(
                    key: const ValueKey('photos-view-all'),
                    onTap: () => onViewAllChanged(!viewAll),
                    child: Container(
                      height: 44,
                      padding: const EdgeInsets.symmetric(horizontal: 14),
                      margin: const EdgeInsets.only(left: 10),
                      decoration: viewAll
                          ? BoxDecoration(
                              color: PbColors.amberTint,
                              borderRadius: BorderRadius.circular(22),
                              border:
                                  Border.all(color: PbColors.amberTintBorder),
                            )
                          : _pillDecoration,
                      child: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Icon(Icons.group_rounded,
                              size: 18,
                              color: viewAll ? PbColors.amber : PbColors.text2),
                          const SizedBox(width: 6),
                          Text('全部用户',
                              style: TextStyle(
                                  color:
                                      viewAll ? PbColors.amber : PbColors.text,
                                  fontSize: 13,
                                  fontWeight: FontWeight.w600)),
                        ],
                      ),
                    ),
                  ),
                ),
              if (!compact && devices.isNotEmpty)
                Container(
                  height: 44,
                  padding: const EdgeInsets.fromLTRB(16, 0, 12, 0),
                  margin: const EdgeInsets.only(left: 10),
                  decoration: _pillDecoration,
                  child: DropdownButtonHideUnderline(
                    child: DropdownButton<String?>(
                      value: selectedDeviceId,
                      isDense: true,
                      iconSize: 18,
                      iconEnabledColor: PbColors.text2,
                      dropdownColor: PbColors.surface2,
                      borderRadius: BorderRadius.circular(PbRadii.navPill),
                      style: _menuText,
                      hint: const Text('全部设备', style: _menuText),
                      items: [
                        const DropdownMenuItem(
                          value: null,
                          child: Text('全部设备', style: _menuText),
                        ),
                        ...devices.map((d) => DropdownMenuItem(
                              value: d['id'] as String,
                              child: Text(
                                d['name'] as String? ?? '未知设备',
                                style: _menuText,
                              ),
                            )),
                      ],
                      onChanged: onDeviceChanged,
                    ),
                  ),
                ),
              const SizedBox(width: 10),
              _CircleToolbarButton(
                icon: Icons.refresh_rounded,
                onTap: onRefresh,
              ),
              const SizedBox(width: 10),
              _SearchField(width: compact ? 180 : 280),
            ],
          ),
        ),
      );
    });
  }
}

/// The surface pill the toolbar's controls sit on.
final BoxDecoration _pillDecoration = BoxDecoration(
  color: PbColors.surface,
  borderRadius: BorderRadius.circular(22),
  border: Border.all(color: PbColors.hairline),
);

class _CircleToolbarButton extends StatelessWidget {
  final IconData icon;
  final VoidCallback onTap;

  const _CircleToolbarButton({required this.icon, required this.onTap});

  @override
  Widget build(BuildContext context) {
    return GestureDetector(
      onTap: onTap,
      child: Container(
        width: 44,
        height: 44,
        decoration: _pillDecoration,
        child: Icon(icon, size: 20, color: PbColors.text),
      ),
    );
  }
}

class _SearchField extends StatelessWidget {
  final double width;

  const _SearchField({required this.width});

  @override
  Widget build(BuildContext context) {
    return Container(
      width: width,
      height: 44,
      padding: const EdgeInsets.symmetric(horizontal: 14),
      decoration: _pillDecoration,
      child: const Row(
        children: [
          Icon(Icons.search_rounded, size: 18, color: PbColors.text2),
          SizedBox(width: 8),
          Text('搜索', style: TextStyle(color: PbColors.text3, fontSize: 14)),
        ],
      ),
    );
  }
}

class _PhotoTile extends StatelessWidget {
  final Photo photo;
  final ApiService api;
  final VoidCallback onTap;

  const _PhotoTile({
    required this.photo,
    required this.api,
    required this.onTap,
  });

  @override
  Widget build(BuildContext context) {
    return GestureDetector(
      onTap: onTap,
      child: ClipRRect(
        borderRadius: BorderRadius.circular(PbRadii.thumb),
        clipBehavior: Clip.antiAlias,
        child: Stack(
          fit: StackFit.expand,
          children: [
            const ColoredBox(color: PbColors.surface),
            Image.network(
              api.thumbUrl(photo.id, 'medium'),
              headers: api.mediaHeaders,
              fit: BoxFit.cover,
              errorBuilder: (_, __, ___) => const ColoredBox(
                color: PbColors.surface2,
                child: Icon(
                  Icons.photo_rounded,
                  color: PbColors.text3,
                  size: 32,
                ),
              ),
            ),
            if (photo.isOthers)
              Positioned(
                  right: 6, bottom: 6, child: PhotoOwnerTag(photo.ownerName)),
            if (photo.isVideo)
              const Positioned(
                left: 6,
                bottom: 6,
                child: _TileBadge(icon: Icons.play_arrow_rounded),
              ),
            // Matches the phone grid, so a Live Photo is recognisable as one
            // before it is opened.
            if (photo.isLivePhoto)
              const Positioned(
                top: 6,
                left: 6,
                child: _TileBadge(icon: Icons.motion_photos_on_rounded),
              ),
            // One shot standing for a burst the node grouped, as on the phone.
            if (photo.isBurstRepresentative && photo.burstCount > 1)
              Positioned(
                top: 6,
                right: 6,
                child: _TileBadge(
                  icon: Icons.burst_mode_rounded,
                  label: '${photo.burstCount}',
                ),
              ),
          ],
        ),
      ),
    );
  }
}

/// A dark pill over a tile: an icon and, for a burst, its size.
class _TileBadge extends StatelessWidget {
  final IconData icon;
  final String? label;

  const _TileBadge({required this.icon, this.label});

  @override
  Widget build(BuildContext context) {
    return Container(
      height: 20,
      padding: EdgeInsets.symmetric(horizontal: label == null ? 4 : 7),
      decoration: BoxDecoration(
        color: PbColors.overlay,
        borderRadius: BorderRadius.circular(10),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(icon, size: 13, color: PbColors.text),
          if (label != null) ...[
            const SizedBox(width: 4),
            Text(
              label!,
              style: const TextStyle(
                color: PbColors.text,
                fontFamily: PbFonts.mono,
                fontFamilyFallback: PbFonts.monoFallback,
                fontSize: 11,
                height: 1.2,
                fontWeight: FontWeight.w500,
              ),
            ),
          ],
        ],
      ),
    );
  }
}

class _EmptyState extends StatelessWidget {
  final IconData icon;
  final String title;
  final String subtitle;
  final Widget? action;

  const _EmptyState({
    required this.icon,
    required this.title,
    required this.subtitle,
    this.action,
  });

  @override
  Widget build(BuildContext context) {
    return Center(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(icon, size: 62, color: PbColors.text3),
          const SizedBox(height: 14),
          Text(
            title,
            style: const TextStyle(
              fontSize: 18,
              height: 26 / 18,
              fontWeight: FontWeight.w700,
              color: PbColors.text,
            ),
          ),
          const SizedBox(height: 6),
          ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 420),
            child: Text(
              subtitle,
              textAlign: TextAlign.center,
              style: const TextStyle(fontSize: 13, color: PbColors.text2),
            ),
          ),
          if (action != null) ...[
            const SizedBox(height: 16),
            action!,
          ],
        ],
      ),
    );
  }
}
