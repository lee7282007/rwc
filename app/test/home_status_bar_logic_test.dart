import 'package:flutter_test/flutter_test.dart';
import 'package:flutter/widgets.dart';
import 'package:rwc_app/models/photo.dart';
import 'package:rwc_app/models/timeline_photo.dart';
import 'package:rwc_app/screens/home_screen.dart';
import 'package:rwc_app/screens/main_screen.dart';
import 'package:rwc_app/screens/nodes_screen.dart';
import 'package:rwc_app/services/registry_service.dart';

void main() {
  test('backup control remains visible when a server URL exists', () {
    expect(
      homeBackupControlVisible(
        serverUrl: 'http://127.0.0.1:49152',
      ),
      isTrue,
    );
  });

  test('connection notice hides direct and relay implementation details', () {
    expect(homeConnectionNotice(isIosRelay: true), isNull);
  });

  test('iOS simulator loopback fallback is limited to reachable simulator runs',
      () {
    expect(
      homeIosSimulatorLoopbackUrl(
        isSimulator: true,
        servicePort: 18081,
        loopbackReachable: true,
      ),
      'http://127.0.0.1:18081',
    );
    expect(
      homeIosSimulatorLoopbackUrl(
        isSimulator: false,
        servicePort: 18081,
        loopbackReachable: true,
      ),
      isNull,
    );
    expect(
      homeIosSimulatorLoopbackUrl(
        isSimulator: true,
        servicePort: 18081,
        loopbackReachable: false,
      ),
      isNull,
    );
  });

  test('home auto-selects only single backup-ready desktop server', () {
    final server = ServerNode(
      nodeId: 'mac-node',
      nodeName: 'Mac mini',
      platform: 'darwin',
      nodeAddress: '192.168.1.2',
      servicePort: 18081,
      backupEnabled: true,
    );

    expect(homeAutoSelectBackupServer([server]), server);
    expect(
      homeAutoSelectBackupServer([
        server,
        ServerNode(
          nodeId: 'other-mac',
          nodeName: 'Other',
          platform: 'darwin',
          nodeAddress: '192.168.1.3',
          servicePort: 18081,
          backupEnabled: true,
        ),
      ]),
      isNull,
    );
    expect(
      homeAutoSelectBackupServer([
        ServerNode(
          nodeId: 'off',
          nodeName: 'Off',
          platform: 'darwin',
          nodeAddress: '192.168.1.4',
          backupEnabled: false,
        ),
      ]),
      isNull,
    );
  });

  test('library header turns immersive only after content scrolls under it',
      () {
    expect(homeLibraryHeaderImmersive(scrollOffset: 0), isFalse);
    expect(homeLibraryHeaderImmersive(scrollOffset: 24), isFalse);
    expect(homeLibraryHeaderImmersive(scrollOffset: 72), isTrue);
  });

  test('library header typography stays below oversized hero scale', () {
    expect(homeLibraryTitleFontSize, lessThanOrEqualTo(46));
    expect(homeLibraryDateFontSize, lessThanOrEqualTo(22));
  });

  test('home refreshes local photos when returning to foreground', () {
    expect(
      homeShouldRefreshLocalPhotosOnResume(state: AppLifecycleState.resumed),
      isTrue,
    );
    expect(
      homeShouldRefreshLocalPhotosOnResume(state: AppLifecycleState.inactive),
      isFalse,
    );
  });

  test('server change can kick off backup even when server URL is unchanged',
      () {
    expect(
      homeShouldStartBackupAfterServerChange(
        backupEnabled: true,
        serverOnline: true,
        isAnyBackupRunning: false,
        serverUrl: 'http://203.0.113.10:18080',
      ),
      isTrue,
    );
    expect(
      homeShouldStartBackupAfterServerChange(
        backupEnabled: true,
        serverOnline: true,
        isAnyBackupRunning: true,
        serverUrl: 'http://203.0.113.10:18080',
      ),
      isFalse,
    );
    expect(
      homeShouldStartBackupAfterServerChange(
        backupEnabled: false,
        serverOnline: true,
        isAnyBackupRunning: false,
        serverUrl: 'http://203.0.113.10:18080',
      ),
      isFalse,
    );
  });

  test('main nav keeps only short-term tabs', () {
    // 工作 first (2026-11-07: the computers' progress), the photo backup second.
    expect(mainNavigationLabels, ['工作', '图片', '音频', '文档', '我的']);
  });

  test('photo timeline search matches names', () {
    final photos = [
      _serverTimelinePhoto('1', 'family-beach.jpg', DateTime(2026, 7, 2)),
      _serverTimelinePhoto('2', 'invoice.png', DateTime(2026, 7, 3)),
    ];

    final visible = homeVisibleTimelinePhotos(
      photos,
      searchQuery: 'beach',
      sortOrder: PhotoTimelineSortOrder.newestFirst,
    );

    expect(visible.map((p) => p.title), ['family-beach.jpg']);
  });

  test('photo timeline sort supports newest and oldest first', () {
    final photos = [
      _serverTimelinePhoto('1', 'old.jpg', DateTime(2024, 1, 1)),
      _serverTimelinePhoto('2', 'new.jpg', DateTime(2026, 1, 1)),
    ];

    expect(
      homeVisibleTimelinePhotos(
        photos,
        searchQuery: '',
        sortOrder: PhotoTimelineSortOrder.newestFirst,
      ).map((p) => p.title),
      ['new.jpg', 'old.jpg'],
    );
    expect(
      homeVisibleTimelinePhotos(
        photos,
        searchQuery: '',
        sortOrder: PhotoTimelineSortOrder.oldestFirst,
      ).map((p) => p.title),
      ['old.jpg', 'new.jpg'],
    );
  });

  test('photo timeline identity is stable per photo', () {
    final serverA =
        _serverTimelinePhoto('server-a', 'a.jpg', DateTime(2026, 1, 1));
    final serverB =
        _serverTimelinePhoto('server-b', 'b.jpg', DateTime(2026, 1, 1));
    final syncedA = TimelinePhoto(
      source: PhotoSource.synced,
      serverPhoto: serverA.serverPhoto,
    );

    expect(homeTimelinePhotoIdentity(serverA), 'remote:server-a');
    expect(homeTimelinePhotoIdentity(syncedA), 'server:server-a');
    expect(
      homeTimelinePhotoIdentity(serverA),
      isNot(homeTimelinePhotoIdentity(serverB)),
    );
  });

  test('album picker keeps local albums only for the minimum version', () {
    final entries = homeLocalAlbumPickerEntries([
      const LocalAlbumSummary(id: 'all', name: '全部图片', count: 12),
      const LocalAlbumSummary(id: 'vue', name: 'VUE', count: 3),
      const LocalAlbumSummary(id: 'taobao', name: '手机淘宝', count: 4),
    ]);

    expect(entries.map((e) => e.title), ['全部图片', 'VUE', '手机淘宝']);
    expect(entries.any((e) => e.title == '共享相册'), isFalse);
  });

  test('collections page sections are local-only for now', () {
    final sections = homeLocalCollectionsSections([
      const LocalAlbumSummary(id: 'all', name: '全部图片', count: 12),
      const LocalAlbumSummary(id: 'fav', name: 'Favorites', count: 3),
      const LocalAlbumSummary(id: 'vue', name: 'VUE', count: 2),
    ]);

    expect(sections.map((s) => s.title), ['Albums']);
    expect(sections.single.albums.map((a) => a.title),
        ['全部图片', 'Favorites', 'VUE']);
    expect(sections.any((s) => s.title == 'Shared Albums'), isFalse);
  });

  test('collections page uses compact mobile sizing', () {
    expect(homeCollectionsTitleFontSize, lessThanOrEqualTo(36));
    expect(homeCollectionsSectionFontSize, lessThanOrEqualTo(26));
    expect(homeCollectionsCardWidth, lessThanOrEqualTo(112));
    expect(homeCollectionsCardHeight, lessThanOrEqualTo(124));
    expect(homeCollectionsCircleButtonSize, lessThanOrEqualTo(48));
  });

  test('server timeline photos identify videos by mime type', () {
    final photo = _serverTimelinePhoto(
      'video-1',
      'upload.mp4',
      DateTime(2026, 7, 7),
      mimeType: 'video/mp4',
    );

    expect(photo.isVideo, isTrue);
  });

  test('nodes auto backup copy explains state and missing server', () {
    expect(
      nodesAutoBackupSubtitle(enabled: true, hasServer: true),
      '已开启，连接到服务器后会自动开始',
    );
    expect(
      nodesAutoBackupSubtitle(enabled: false, hasServer: true),
      '已关闭',
    );
    expect(
      nodesAutoBackupSubtitle(enabled: false, hasServer: false),
      '请先选择备份服务器',
    );
    expect(nodesCanEnableAutoBackup(hasServer: false), isFalse);
    expect(nodesCanEnableAutoBackup(hasServer: true), isTrue);
    expect(nodesShowTerminalAction(), isFalse);
  });
}

TimelinePhoto _serverTimelinePhoto(
  String id,
  String filename,
  DateTime date, {
  String mimeType = 'image/jpeg',
}) {
  return TimelinePhoto(
    source: PhotoSource.remoteOnly,
    serverPhoto: Photo(
      id: id,
      filename: filename,
      mimeType: mimeType,
      size: 100,
      width: 10,
      height: 10,
      createdAt: date,
      checksum: id,
      hasThumb: false,
    ),
  );
}
