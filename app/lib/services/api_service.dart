import 'dart:convert';

import 'package:dio/dio.dart';
import 'package:flutter/foundation.dart' show visibleForTesting;
import '../documents/document_models.dart';
import '../materials/material_models.dart';
import '../models/node_user.dart';
import '../models/home_zone.dart';
import '../models/node_recording.dart';
import '../models/person.dart';
import '../models/photo.dart';
import '../models/shared_album.dart';
import 'node_credentials.dart';
import 'relay_cert_status.dart';

/// One page of photos plus the total size of the view it came from.
class PhotoPage {
  final List<Photo> photos;
  final int total;
  const PhotoPage({required this.photos, required this.total});
}

/// Adds the cursor of a paged listing to [params]: the time the previous page
/// ended at, in UTC (an offset-less local time is not one the node can read),
/// and the id of the photo it ended on, which only means something with it.
void _putPageCursor(
    Map<String, dynamic> params, DateTime? before, String? beforeId) {
  if (before == null) return;
  params['before'] = before.toUtc().toIso8601String();
  if (beforeId != null && beforeId.isNotEmpty) params['before_id'] = beforeId;
}

/// Headers for a media request, for call sites that have the pieces but no
/// [ApiService] instance to hand.
Map<String, String> mediaRequestHeaders({
  String? deviceId,
  String? localToken,
  String? accessToken,
  String? deviceToken,
}) =>
    {
      if (deviceId != null && deviceId.trim().isNotEmpty)
        'X-Device-ID': deviceId.trim(),
      if (localToken != null && localToken.trim().isNotEmpty)
        'X-Local-Token': localToken.trim(),
      if (accessToken != null && accessToken.trim().isNotEmpty)
        'Authorization': 'Bearer ${accessToken.trim()}',
      // Verified against the node's own database, so it outlives an expired
      // account token and a registry that can't be reached to refresh one.
      if (deviceToken != null && deviceToken.trim().isNotEmpty)
        'X-Device-Token': deviceToken.trim(),
    };

class ApiService {
  final String baseUrl;
  final String? deviceId;

  /// Secret proving this is the desktop app talking to the node it spawned.
  /// Only set on desktop; phone clients authenticate with an account token.
  final String? localToken;

  late final Dio _dio;

  /// Account token, when the client is signed in. Sent on media requests so
  /// the node can attribute them once enforcement is on.
  final String? accessToken;

  ApiService(this.baseUrl, {this.deviceId, this.localToken, this.accessToken}) {
    _dio = Dio(BaseOptions(
      baseUrl: baseUrl,
      connectTimeout: const Duration(seconds: 5),
      receiveTimeout: const Duration(seconds: 30),
      headers: {
        if (deviceId != null && deviceId!.isNotEmpty) 'X-Device-ID': deviceId,
        if (localToken != null && localToken!.isNotEmpty)
          'X-Local-Token': localToken,
      },
    ));

    // Attach the account token per request rather than at construction: it can
    // arrive after this instance is built (login) and change under it (refresh),
    // and ApiService is constructed ad hoc all over the app.
    _dio.interceptors
        .add(InterceptorsWrapper(onRequest: (options, handler) async {
      if (!options.headers.containsKey('Authorization')) {
        final token = accessToken?.trim().isNotEmpty == true
            ? accessToken!.trim()
            : await NodeCredentials.token();
        if (token.isNotEmpty) {
          options.headers['Authorization'] = 'Bearer $token';
        }
      }
      handler.next(options);
    }));
    // Say so when the relay's certificate is refused (中转证书到期提醒).
    RelayTlsWatch.attach(_dio);
  }

  /// The HTTP client, for tests that answer requests themselves.
  @visibleForTesting
  Dio get dio => _dio;

  /// Register this device with the server using a Bearer JWT token.
  /// Returns the device_id assigned by the server.
  Future<String> registerDevice({
    required String name,
    required String platform,
    required String accessToken,
    String? deviceId,
  }) async {
    final resp = await _dio.post(
      '/api/devices/register',
      data: {
        'name': name,
        'platform': platform,
        // Client-owned stable id (IDFV-seeded, Keychain-persisted). The
        // server upserts on it, so one physical device stays one record.
        if (deviceId != null && deviceId.isNotEmpty) 'device_id': deviceId,
      },
      options: Options(headers: {'Authorization': 'Bearer $accessToken'}),
    );
    final data = resp.data as Map<String, dynamic>;
    // The node issues a long-lived device credential here. Background uploads
    // use it instead of the account token, which they cannot refresh while the
    // app is suspended.
    final deviceToken = (data['device_token'] as String?)?.trim() ?? '';
    if (deviceToken.isNotEmpty) {
      await NodeCredentials.saveDeviceToken(deviceToken);
    }
    return data['id'] as String? ?? '';
  }

  /// Check if server is reachable.
  Future<bool> ping() async => await pingStatus() != null;

  /// Like [ping], but hands back the status the node answered with (empty
  /// when it was not JSON), or null when the node is unreachable.
  Future<Map<String, dynamic>?> pingStatus() async {
    try {
      final resp = await _dio.get('/api/system/status');
      if (resp.statusCode != 200) return null;
      final data = resp.data;
      return data is Map<String, dynamic> ? data : <String, dynamic>{};
    } catch (_) {
      return null;
    }
  }

  /// Get system status.
  Future<Map<String, dynamic>> getStatus() async {
    final resp = await _dio.get('/api/system/status');
    return resp.data as Map<String, dynamic>;
  }

  /// Fetch a page of photos. [deviceId] restricts the result to one device
  /// server-side — required for the device picker, since filtering the loaded
  /// page client-side hides every match older than the newest page.
  ///
  /// [before] and [beforeId] are the time and id of the last photo of the
  /// previous page (see TimelinePager): the node resumes right after that
  /// photo, even inside a second it shares with others. Nodes that predate
  /// before_id ignore it and page on the time alone.
  Future<List<Photo>> getPhotos(
      {DateTime? before,
      String? beforeId,
      int limit = 50,
      String? scope,
      String? deviceId,
      bool viewAll = false}) async {
    return (await getPhotoPage(
      before: before,
      beforeId: beforeId,
      limit: limit,
      scope: scope,
      deviceId: deviceId,
      viewAll: viewAll,
    ))
        .photos;
  }

  /// Like [getPhotos], but also returns the library total for this view so a
  /// header can show the real count rather than the size of one page.
  ///
  /// [viewAll] asks for every user's photos (the owner's 全部用户 view);
  /// the node grants it only to its owner and the desktop app beside it, and
  /// lists everyone else's own photos either way.
  ///
  /// [includeShared] mixes in the photos of albums shared with this account
  /// (「显示共享给我的照片」). Ignored with a [deviceId] filter.
  Future<PhotoPage> getPhotoPage(
      {DateTime? before,
      String? beforeId,
      int limit = 50,
      String? scope,
      String? deviceId,
      bool viewAll = false,
      bool includeShared = false}) async {
    final params = <String, dynamic>{'limit': limit};
    _putPageCursor(params, before, beforeId);
    if (scope != null) {
      params['scope'] = scope;
    }
    if (viewAll) {
      params['view'] = 'all';
    }
    if (includeShared) {
      params['include_shared'] = '1';
    }
    if (deviceId != null && deviceId.isNotEmpty) {
      params['device_id'] = deviceId;
    }
    final resp = await _dio.get('/api/photos', queryParameters: params);
    final list = resp.data['photos'] as List<dynamic>?;
    final photos = list == null
        ? <Photo>[]
        : list.map((j) => Photo.fromJson(j as Map<String, dynamic>)).toList();
    // Older nodes don't send a total; fall back to what we received.
    final total = (resp.data['total'] as num?)?.toInt() ?? photos.length;
    return PhotoPage(photos: photos, total: total);
  }

  /// Every client asset id the node has stored, in one response.
  ///
  /// Prefer this over paging through /api/photos when the question is "is this
  /// asset backed up": it is one request, and nodes that predate before_id
  /// page on capture time alone, so photos sharing a timestamp across a page
  /// boundary get skipped — which reads as "not backed up" for photos that are
  /// in fact safely stored.
  Future<List<String>> getBackedUpAssetIds() async {
    final resp = await _dio.get('/api/photos/backed-up-assets');
    final ids = resp.data['asset_ids'] as List<dynamic>?;
    if (ids == null) return [];
    return ids.whereType<String>().toList();
  }

  /// Geotagged photos clustered onto a grid, for the map view. [cell] is the
  /// grid size in degrees — scale it with map zoom so the pin count stays sane.
  Future<PlacesResult> getPlaces({double cell = 0.05}) async {
    final resp =
        await _dio.get('/api/photos/places', queryParameters: {'cell': cell});
    final raw = resp.data['places'] as List<dynamic>?;
    return PlacesResult(
      places: (raw ?? [])
          .map((j) => Place.fromJson(j as Map<String, dynamic>))
          .toList(),
      locatedTotal: (resp.data['located_total'] as num?)?.toInt() ?? 0,
    );
  }

  /// Photos inside a map viewport or a clicked cluster.
  Future<List<Photo>> getPhotosInBounds({
    required double minLat,
    required double maxLat,
    required double minLon,
    required double maxLon,
    int limit = 200,
  }) async {
    final resp = await _dio.get('/api/photos/in-bounds', queryParameters: {
      'min_lat': minLat,
      'max_lat': maxLat,
      'min_lon': minLon,
      'max_lon': maxLon,
      'limit': limit,
    });
    final list = resp.data['photos'] as List<dynamic>?;
    if (list == null) return [];
    return list.map((j) => Photo.fromJson(j as Map<String, dynamic>)).toList();
  }

  /// Headers that image widgets must send themselves.
  ///
  /// `Image.network` and `CachedNetworkImage` open their own HTTP connections
  /// and never touch this client, so they inherit none of its headers. Every
  /// such call site has to pass these explicitly or its requests arrive
  /// anonymous — which is fine today and a blank screen once the node starts
  /// enforcing auth.
  Map<String, String> get mediaHeaders => mediaRequestHeaders(
        deviceId: deviceId,
        localToken: localToken,
        // Image widgets build headers synchronously, so they read the cache
        // rather than awaiting the provider.
        accessToken: accessToken?.trim().isNotEmpty == true
            ? accessToken
            : NodeCredentials.cachedToken,
        deviceToken: NodeCredentials.deviceToken,
      );

  /// Build thumbnail URL.
  String thumbUrl(String photoId, String size) {
    return '$baseUrl/api/photos/$photoId/thumb/$size';
  }

  /// URL for watching a video.
  ///
  /// Prefer this over [originalUrl] for playback: the node serves a 720p
  /// rendition with the index at the front, which is what makes a multi-GB
  /// phone video watchable over the relay. Falls back to the original
  /// server-side when no rendition exists yet.
  String playUrl(String photoId) => '$baseUrl/api/photos/$photoId/play';

  /// Build original file URL.
  String originalUrl(String photoId) {
    return '$baseUrl/api/photos/$photoId/original';
  }

  /// Fetch devices list.
  Future<List<Map<String, dynamic>>> getDevices() async {
    final resp = await _dio.get('/api/devices');
    final list = resp.data['devices'] as List<dynamic>?;
    if (list == null) return [];
    return list.cast<Map<String, dynamic>>();
  }

  /// Send heartbeat to mark device as online.
  Future<void> heartbeat(String deviceId) async {
    await _dio.put('/api/devices/$deviceId/heartbeat');
  }

  /// Delete a device by ID.
  Future<void> deleteDevice(String deviceId) async {
    await _dio.delete('/api/devices/$deviceId');
  }

  /// Get network status (node address + paired devices).
  Future<Map<String, dynamic>> getNetworkStatus() async {
    final resp = await _dio.get('/api/network/status');
    return resp.data as Map<String, dynamic>;
  }

  /// Get network connection logs (debug).
  Future<List<Map<String, dynamic>>> getNetworkLogs() async {
    final resp = await _dio.get('/api/network/logs');
    final list = resp.data['logs'] as List<dynamic>?;
    if (list == null) return [];
    return list.cast<Map<String, dynamic>>();
  }

  /// Start importing a local folder's media into the library (desktop only).
  Future<void> startImport(String path) async {
    await _dio.post('/api/import', data: {'path': path});
  }

  /// Poll import progress.
  Future<Map<String, dynamic>> importStatus() async {
    final resp = await _dio.get('/api/import/status');
    return resp.data as Map<String, dynamic>;
  }

  /// Get server config.
  Future<Map<String, dynamic>> getConfig() async {
    final resp = await _dio.get('/api/config');
    final config = resp.data as Map<String, dynamic>;
    _rememberHomeZone(config);
    return config;
  }

  /// Update server config.
  Future<Map<String, dynamic>> updateConfig(
      Map<String, dynamic> updates) async {
    final resp = await _dio.put('/api/config', data: updates);
    final config = resp.data as Map<String, dynamic>;
    _rememberHomeZone(config);
    return config;
  }

  Future<HomeZone?>? _homeZone;

  /// The node's home time zone, which the desktop shows capture times in.
  /// Fetched once and kept; a config read or change refreshes it. Null when
  /// the node does not say (callers fall back to [HomeZone.fallback]).
  Future<HomeZone?> homeZone() => _homeZone ??= getConfig()
          .then((config) => HomeZone.fromConfig(config))
          .catchError((Object _) {
        _homeZone = null; // ask again next time
        return null;
      });

  void _rememberHomeZone(Map<String, dynamic> config) {
    final zone = HomeZone.fromConfig(config);
    if (zone != null) _homeZone = Future.value(zone);
  }

  /// Delete a photo by ID.
  Future<void> deletePhoto(String id) async {
    await _dio.delete('/api/photos/$id');
  }

  /// The fixed loopback port serving WeChat sync management and the MCP
  /// endpoint. It is never the main node port and is never forwarded, so chat
  /// history stays on this machine.
  static const int wechatLocalPort = 18083;

  String get _wechatBase => 'http://127.0.0.1:$wechatLocalPort';

  /// Current WeChat sync status (last run, counts, errors). Only reachable when
  /// sync is enabled and the loopback server is up.
  Future<Map<String, dynamic>> wechatStatus() async {
    final resp = await Dio().get('$_wechatBase/wechat/status');
    return resp.data as Map<String, dynamic>;
  }

  /// Trigger one sync pass now, returning the resulting status.
  Future<Map<String, dynamic>> wechatSyncNow() async {
    final resp = await Dio().post('$_wechatBase/wechat/sync');
    return resp.data as Map<String, dynamic>;
  }

  /// Progress of the photo library's AI index: text in pictures, place names,
  /// video transcripts, and what it is waiting on.
  Future<Map<String, dynamic>> libraryStatus() async {
    final resp = await Dio().get('$_wechatBase/library/status');
    return resp.data as Map<String, dynamic>;
  }

  /// The Claude Code MCP config for WeChat and the photo library.
  Future<String> mcpConfig() async {
    final resp = await Dio().get('$_wechatBase/mcp-config');
    return (resp.data as Map)['config'] as String;
  }

  // ── People (人物) API, loopback only ──
  //
  // Faces, names and crops never leave this machine: these routes exist only
  // on the loopback port, which is never forwarded. The node guards them by
  // address and Host, so the client sends no token.

  late final Dio _localDio = Dio(BaseOptions(
      baseUrl: _wechatBase,
      connectTimeout: const Duration(seconds: 5),
      receiveTimeout: const Duration(seconds: 60)));

  /// The loopback client the people calls use, for tests that answer
  /// requests themselves.
  @visibleForTesting
  Dio get localDio => _localDio;

  String _personPath(String key) => '/people/${Uri.encodeComponent(key)}';

  /// Runs one people call. A refusal ({"error", "message"}) becomes a
  /// [PeopleApiException] with its code; anything else that stops the
  /// request (no node, a guard's plain-text answer) is code "network".
  Future<T> _peopleCall<T>(Future<T> Function() call) async {
    try {
      return await call();
    } on DioException catch (e) {
      final data = e.response?.data;
      if (data is Map && data['error'] != null) {
        throw PeopleApiException(
            '${data['error']}', '${data['message'] ?? ''}');
      }
      throw const PeopleApiException('network', '连不上本机节点');
    }
  }

  /// Everyone the node has grouped, the "这是你吗？" question and progress.
  Future<PeopleOverview> peopleOverview() => _peopleCall(() async {
        final resp = await _localDio.get('/people');
        return PeopleOverview.fromJson(resp.data as Map<String, dynamic>);
      });

  /// One person or group. The card's key is the current one, which differs
  /// from [key] when the group was renumbered or merged since.
  Future<PersonDetail> personDetail(String key) => _peopleCall(() async {
        final resp = await _localDio.get(_personPath(key));
        return PersonDetail.fromJson(resp.data as Map<String, dynamic>);
      });

  /// A page of a person's faces, in the order the detail lists them.
  Future<FacePage> personFaces(String key, {int offset = 0, int limit = 200}) =>
      _peopleCall(() async {
        final resp = await _localDio.get('${_personPath(key)}/faces',
            queryParameters: {'offset': offset, 'limit': limit});
        return FacePage.fromJson(resp.data as Map<String, dynamic>);
      });

  /// A page of the photos a person is in, newest first. [before] and
  /// [beforeId] are the last photo of the previous page (PersonPhotosPager).
  Future<PhotoPage> personPhotos(String key,
          {DateTime? before, String? beforeId, int limit = 100}) =>
      _peopleCall(() async {
        final params = <String, dynamic>{'limit': limit};
        _putPageCursor(params, before, beforeId);
        final resp = await _localDio.get('${_personPath(key)}/photos',
            queryParameters: params);
        final list = resp.data['photos'] as List<dynamic>?;
        final photos = list == null
            ? <Photo>[]
            : list
                .map((j) => Photo.fromJson(j as Map<String, dynamic>))
                .toList();
        final total = (resp.data['total'] as num?)?.toInt() ?? photos.length;
        return PhotoPage(photos: photos, total: total);
      });

  /// Changes a person's name, 称呼, hidden state or "me". Only the fields
  /// given are sent; the node leaves the others alone.
  Future<PeopleWrite> updatePerson(String key,
          {String? name, List<String>? aliases, bool? hidden, bool? isMe}) =>
      _peopleWrite(() => _localDio.put(_personPath(key), data: {
            if (name != null) 'name': name,
            if (aliases != null) 'aliases': aliases,
            if (hidden != null) 'hidden': hidden,
            if (isMe != null) 'is_me': isMe,
          }));

  /// Merges [key] into [into]; the answer's key is [into]'s.
  Future<PeopleWrite> mergePerson(String key, String into) => _peopleWrite(
      () => _localDio.post('${_personPath(key)}/merge', data: {'into': into}));

  /// Splits [from], merged earlier, off [key] again; the answer's key is
  /// [from]'s.
  Future<PeopleWrite> unmergePerson(String key, String from) =>
      _peopleWrite(() =>
          _localDio.post('${_personPath(key)}/unmerge', data: {'from': from}));

  /// 不是这个人: these faces are not [key].
  Future<PeopleWrite> removeFaces(String key, List<FaceRef> faces) =>
      _peopleWrite(() => _localDio.post('${_personPath(key)}/remove', data: {
            'faces': [for (final f in faces) f.toJson()]
          }));

  /// 移到新人物: these faces become a new person, whose key is the answer's.
  Future<PeopleWrite> splitFaces(String key, List<FaceRef> faces) =>
      _peopleWrite(() => _localDio.post('${_personPath(key)}/split', data: {
            'faces': [for (final f in faces) f.toJson()]
          }));

  /// Links a person to a phone contact (`phone_contact`, the contact's id)
  /// or a WeChat contact (`wechat`, the wxid).
  Future<PeopleWrite> linkPerson(String key, String kind, String ref) =>
      _peopleWrite(() => _localDio
          .post('${_personPath(key)}/link', data: {'kind': kind, 'ref': ref}));

  Future<PeopleWrite> unlinkPerson(String key, String kind, String ref) =>
      _peopleWrite(() => _localDio.post('${_personPath(key)}/unlink',
          data: {'kind': kind, 'ref': ref}));

  /// Records 不是 for a suggested WeChat contact of [key] (undoable with 撤销).
  Future<PeopleWrite> rejectLink(String key, String kind, String ref) =>
      _peopleWrite(() => _localDio.post('${_personPath(key)}/reject-link',
          data: {'kind': kind, 'ref': ref}));

  Future<PeopleWrite> _peopleWrite(Future<Response<dynamic>> Function() send) =>
      _peopleCall(() async {
        final resp = await send();
        return PeopleWrite.fromJson(resp.data as Map<String, dynamic>);
      });

  /// Answers "这是你吗？" for the group or person [key].
  Future<void> answerMePrompt(String key, bool yes) => _peopleCall(() async {
        await _localDio.post('/people/me-prompt',
            data: {'key': key, 'answer': yes ? 'yes' : 'no'});
      });

  /// Undoes the latest people change; returns "已撤销：…".
  Future<String> undoPeopleChange() => _peopleCall(() async {
        final resp =
            await _localDio.post('/people/undo', data: <String, dynamic>{});
        return (resp.data as Map)['summary'] as String? ?? '';
      });

  /// Phone and WeChat contacts matching [query], for 对上联系人.
  Future<PeopleContactSearch> searchPeopleContacts(String query) =>
      _peopleCall(() async {
        final resp = await _localDio
            .get('/people/contacts', queryParameters: {'q': query});
        return PeopleContactSearch.fromJson(resp.data as Map<String, dynamic>);
      });

  /// Deletes the face index (names and other marks are kept). False when a
  /// copy on the data drive could not be removed now (the drive is not
  /// connected); the node's next copy empties it.
  Future<bool> deleteFaceIndex() => _peopleCall(() async {
        final resp = await _localDio
            .post('/faces/index/delete', data: <String, dynamic>{});
        return (resp.data as Map)['drive_copies_removed'] == true;
      });

  /// A face cut from its photo's preview by the node, kept only in its
  /// memory. Loads with Image.network and no headers.
  String faceCropUrl(FaceRef face, {int size = 160}) =>
      '$_wechatBase/people/crop?photo=${Uri.encodeQueryComponent(face.photoId)}'
      '&box=${face.boxParam}&size=$size';

  /// Build QR code image URL.
  String qrImageUrl() {
    return '$baseUrl/qr.png';
  }

  /// Get QR payload JSON (dynamic, changes every 30s).
  Future<Map<String, dynamic>> getQrPayload() async {
    final resp = await _dio.get('/qr.json');
    return resp.data as Map<String, dynamic>;
  }

  // ── Pairing API ──

  /// Phone sends pair request after scanning QR.
  Future<Map<String, dynamic>> requestPair({
    required String token,
    required int ts,
    required String deviceName,
    required String platform,
    String? nodeAddress,
  }) async {
    final data = {
      'token': token,
      'ts': ts,
      'device_name': deviceName,
      'platform': platform,
    };
    if (nodeAddress != null && nodeAddress.isNotEmpty) {
      data['node_address'] = nodeAddress;
    }
    final resp = await _dio.post('/api/pair', data: data);
    return resp.data as Map<String, dynamic>;
  }

  /// Desktop polls for pending pair requests.
  Future<List<Map<String, dynamic>>> getPendingPairs() async {
    final resp = await _dio.get('/api/pair/pending');
    final list = resp.data['requests'] as List<dynamic>?;
    if (list == null) return [];
    return list.cast<Map<String, dynamic>>();
  }

  /// Desktop confirms a pair request.
  Future<Map<String, dynamic>> confirmPair(String requestId) async {
    final resp = await _dio.post('/api/pair/confirm/$requestId');
    return resp.data as Map<String, dynamic>;
  }

  /// Desktop rejects a pair request.
  Future<void> rejectPair(String requestId) async {
    await _dio.post('/api/pair/reject/$requestId');
  }

  /// Phone polls for pair status.
  Future<Map<String, dynamic>> getPairStatus(String requestId) async {
    final resp = await _dio.get('/api/pair/status/$requestId');
    return resp.data as Map<String, dynamic>;
  }

  // ── Album API ──

  /// Create a shared album.
  Future<SharedAlbum> createAlbum(String name) async {
    final resp = await _dio.post('/api/albums', data: {'name': name});
    return SharedAlbum.fromJson(resp.data as Map<String, dynamic>);
  }

  /// List all shared albums.
  /// Meeting recordings on the node, newest first, and the folder holding
  /// them (the folder only comes back for the desktop app).
  Future<RecordingList> listRecordings() async {
    final resp = await _dio.get('/api/recordings');
    return RecordingList.fromJson(resp.data as Map<String, dynamic>);
  }

  /// Renames a recording, which renames its file on the node.
  Future<NodeRecording> renameRecording(String id, String title) async {
    final resp =
        await _dio.patch('/api/recordings/$id', data: {'title': title});
    return NodeRecording.fromJson(resp.data as Map<String, dynamic>);
  }

  Future<List<SharedAlbum>> getAlbums() async {
    final resp = await _dio.get('/api/albums');
    final list = resp.data['albums'] as List<dynamic>?;
    if (list == null) return [];
    return list
        .map((j) => SharedAlbum.fromJson(j as Map<String, dynamic>))
        .toList();
  }

  /// Get album detail with photos. [before] and [beforeId] are the
  /// response's next_cursor and next_before_id, for the page after it.
  Future<Map<String, dynamic>> getAlbumDetail(String id,
      {DateTime? before, String? beforeId, int limit = 50}) async {
    final params = <String, dynamic>{'limit': limit};
    _putPageCursor(params, before, beforeId);
    final resp = await _dio.get('/api/albums/$id', queryParameters: params);
    return resp.data as Map<String, dynamic>;
  }

  /// Update album name.
  Future<SharedAlbum> updateAlbum(String id, String name) async {
    final resp = await _dio.put('/api/albums/$id', data: {'name': name});
    return SharedAlbum.fromJson(resp.data as Map<String, dynamic>);
  }

  /// Delete album.
  Future<void> deleteAlbum(String id) async {
    await _dio.delete('/api/albums/$id');
  }

  /// Add photos to album.
  Future<void> addPhotosToAlbum(String albumId, List<String> photoIds) async {
    await _dio
        .post('/api/albums/$albumId/photos', data: {'photo_ids': photoIds});
  }

  /// The accounts that use this node: who an album can be shared with.
  Future<List<NodeUser>> getNodeUsers() async =>
      _nodeUsers(await _dio.get('/api/system/users'));

  /// Has the node read its roster from the registry now, after a user was
  /// invited or removed; it otherwise does within ten minutes.
  Future<List<NodeUser>> syncNodeUsers() async =>
      _nodeUsers(await _dio.post('/api/system/users/sync'));

  List<NodeUser> _nodeUsers(Response<dynamic> resp) => [
        for (final u in (resp.data['users'] as List? ?? const []))
          NodeUser.fromJson(u as Map<String, dynamic>)
      ];

  List<AlbumMember> _albumMembers(Response<dynamic> resp) => [
        for (final m in (resp.data['members'] as List? ?? const []))
          AlbumMember.fromJson(m as Map<String, dynamic>)
      ];

  Future<List<AlbumMember>> getAlbumMembers(String albumId) async =>
      _albumMembers(await _dio.get('/api/albums/$albumId/members'));

  /// Gives a user a place on an album, or changes it.
  Future<List<AlbumMember>> setAlbumMember(
          String albumId, String userId, AlbumRole role) async =>
      _albumMembers(await _dio.post('/api/albums/$albumId/members',
          data: {'user_id': userId, 'role': role.name}));

  Future<List<AlbumMember>> removeAlbumMember(
          String albumId, String userId) async =>
      _albumMembers(await _dio.delete('/api/albums/$albumId/members/$userId'));

  /// Shows an album to every user of the node, or only to those on it.
  Future<void> setAlbumForEveryone(String albumId, bool on) async {
    await _dio.put('/api/albums/$albumId',
        data: {'audience': on ? 'all' : 'members'});
  }

  /// Remove photo from album.
  Future<void> removePhotoFromAlbum(String albumId, String photoId) async {
    await _dio.delete('/api/albums/$albumId/photos/$photoId');
  }

  // ---- 素材区 (/api/materials)

  static MaterialItem _material(Response<dynamic> resp) =>
      MaterialItem.fromJson((resp.data as Map<String, dynamic>)['material']
          as Map<String, dynamic>);

  /// Materials right in [folder] (and below it with [recursive]), or of
  /// every folder when it is empty; or those in the trash. [root] is the
  /// 素材区 on this computer's disk.
  Future<({List<MaterialItem> items, String root})> listMaterials({
    String folder = '',
    bool recursive = true,
    String kind = '',
    String query = '',
    bool trash = false,
    int limit = 200,
    int offset = 0,
  }) =>
      _docsCall(() async {
        final resp = await _dio.get('/api/materials', queryParameters: {
          if (folder.isNotEmpty) 'folder': folder,
          if (recursive) 'recursive': '1',
          if (kind.isNotEmpty) 'kind': kind,
          if (query.isNotEmpty) 'q': query,
          if (trash) 'trash': '1',
          'limit': limit,
          if (offset > 0) 'offset': offset,
        });
        final j = resp.data as Map<String, dynamic>;
        return (
          items: [
            for (final m in (j['materials'] as List<dynamic>? ?? const []))
              MaterialItem.fromJson(m as Map<String, dynamic>)
          ],
          root: j['root'] as String? ?? '',
        );
      });

  /// The folders, and whether the node is looking through them right now.
  Future<({List<MaterialFolder> folders, bool scanning})> materialFolders() =>
      _docsCall(() async {
        final resp = await _dio.get('/api/materials/folders');
        final j = resp.data as Map<String, dynamic>;
        return (
          folders: [
            for (final f in (j['folders'] as List<dynamic>? ?? const []))
              MaterialFolder.fromJson(f as Map<String, dynamic>)
          ],
          scanning: j['scanning'] == true,
        );
      });

  /// One material as it is now, and where its file is on this computer.
  Future<({MaterialItem item, String path})> material(int id) =>
      _docsCall(() async {
        final resp = await _dio.get('/api/materials/$id');
        return (
          item: _material(resp),
          path: (resp.data as Map<String, dynamic>)['path'] as String? ?? '',
        );
      });

  Future<MaterialItem> uploadMaterial(String filePath,
          {String folder = '',
          required String name,
          void Function(int sent, int total)? onProgress}) =>
      _docsCall(() async {
        final resp = await _dio.post('/api/materials',
            data: FormData.fromMap({
              'folder': folder,
              'name': name,
              'file': await MultipartFile.fromFile(filePath, filename: name),
            }),
            onSendProgress: onProgress,
            // A video may be many gigabytes: no limit on sending it.
            options: Options(
                sendTimeout: Duration.zero,
                receiveTimeout: const Duration(minutes: 5)));
        return _material(resp);
      });

  Future<void> makeMaterialFolder(String folder) => _docsCall(() async {
        await _dio.post('/api/materials/folders', data: {'folder': folder});
      });

  /// Renames a folder or puts it elsewhere, with everything in it.
  Future<void> moveMaterialFolder(String from, String to) =>
      _docsCall(() async {
        await _dio
            .patch('/api/materials/folders', data: {'from': from, 'to': to});
      });

  /// Has the node look at the folder on the disk now. It answers at once;
  /// [materialFolders] says when it is done.
  Future<void> rescanMaterials() => _docsCall(() async {
        await _dio.post('/api/materials/rescan');
      });

  Future<MaterialItem> moveMaterial(int id, {String? folder, String? name}) =>
      _docsCall(() async => _material(await _dio.patch('/api/materials/$id',
              data: {
                if (folder != null) 'folder': folder,
                if (name != null) 'name': name
              })));

  /// Into the trash for 30 days.
  Future<void> deleteMaterial(int id) => _docsCall(() async {
        await _dio.delete('/api/materials/$id');
      });

  Future<MaterialItem> undeleteMaterial(int id) => _docsCall(
      () async => _material(await _dio.post('/api/materials/$id/undelete')));

  /// How far the node is with a version of this one that plays here, in
  /// percent, or null when it can be played now. The first call for a format
  /// that does not play as it is has the node start on it.
  Future<int?> materialPlayPercent(int id) => _docsCall(() async {
        // One byte is enough to know: a ready answer is the video itself.
        final resp = await _dio.get<ResponseBody>('/api/materials/$id/play',
            options: Options(
                responseType: ResponseType.stream,
                headers: {'Range': 'bytes=0-0'}));
        final bytes = [
          await for (final chunk in resp.data!.stream) ...chunk,
        ];
        if (resp.statusCode != 202) return null;
        final j = jsonDecode(utf8.decode(bytes)) as Map<String, dynamic>;
        return (j['percent'] as num?)?.toInt() ?? 0;
      });

  /// The cover. A file that changes keeps its id, so its time goes in.
  String materialThumbUrl(MaterialItem m) =>
      '$baseUrl/api/materials/${m.id}/thumb?v=${m.mtimeMs}';

  String materialFileUrl(MaterialItem m) =>
      '$baseUrl/api/materials/${m.id}/file?v=${m.mtimeMs}';

  String materialPlayUrl(MaterialItem m) =>
      '$baseUrl/api/materials/${m.id}/play?v=${m.mtimeMs}';

  // ---- 文档区 (/api/documents) and the Wiki (/api/wiki)

  /// Runs a documents or wiki call, turning the node's refusal into a
  /// [DocsException] with what it said.
  Future<T> _docsCall<T>(Future<T> Function() call) async {
    try {
      return await call();
    } on DioException catch (e) {
      final status = e.response?.statusCode ?? 0;
      final data = e.response?.data;
      var msg =
          data is Map && data['error'] is String ? data['error'] as String : '';
      if (msg.isEmpty) {
        msg = switch (status) {
          0 => '连不上存储节点',
          404 => '节点上没有这项功能，先把节点升级到新版本，或在插件里打开它',
          _ => '出错了（$status）',
        };
      }
      throw DocsException(msg, status);
    }
  }

  /// Documents in a folder (and below it with [recursive]), from one chat,
  /// of one project, matching [query], or in the trash.
  Future<DocList> listDocuments({
    String folder = '',
    bool recursive = false,
    String source = '',
    String chat = '',
    String project = '',
    String query = '',
    bool trash = false,
    int limit = 200,
    int offset = 0,
  }) =>
      _docsCall(() async {
        final resp = await _dio.get('/api/documents', queryParameters: {
          if (folder.isNotEmpty) 'folder': folder,
          if (recursive) 'recursive': '1',
          if (source.isNotEmpty) 'source': source,
          if (chat.isNotEmpty) 'chat': chat,
          if (project.isNotEmpty) 'project': project,
          if (query.isNotEmpty) 'q': query,
          if (trash) 'trash': '1',
          'limit': limit,
          if (offset > 0) 'offset': offset,
        });
        final j = resp.data as Map<String, dynamic>;
        return DocList(
          [
            for (final d in (j['documents'] as List<dynamic>? ?? const []))
              Doc.fromJson(d as Map<String, dynamic>)
          ],
          textEnabled: j['text_enabled'] == true,
          root: j['root'] as String? ?? '',
        );
      });

  Future<DocOverview> documentOverview() => _docsCall(() async {
        final resp = await _dio.get('/api/documents/folders');
        return DocOverview.fromJson(resp.data as Map<String, dynamic>);
      });

  Future<DocDetail> documentDetail(int id) => _docsCall(() async {
        final resp = await _dio.get('/api/documents/$id');
        return DocDetail.fromJson(resp.data as Map<String, dynamic>);
      });

  /// The text 文档检索 read from it, [limit] characters from [offset].
  Future<({String text, int total, String status})> documentText(int id,
          {int offset = 0, int limit = 20000}) =>
      _docsCall(() async {
        final resp = await _dio.get('/api/documents/$id/text',
            queryParameters: {'offset': offset, 'limit': limit});
        final j = resp.data as Map<String, dynamic>;
        return (
          text: j['text'] as String? ?? '',
          total: (j['total'] as num?)?.toInt() ?? 0,
          status: j['status'] as String? ?? '',
        );
      });

  /// Saves document [id] (version [rev], or the current one) to [savePath].
  Future<void> downloadDocument(int id, String savePath, {int? rev}) =>
      _docsCall(() async {
        await _dio.download('/api/documents/$id/file', savePath,
            queryParameters: {if (rev != null) 'rev': rev},
            options: Options(receiveTimeout: const Duration(minutes: 10)));
      });

  /// Puts a file into [folder]. Returns the document and what happened
  /// (created, version, unchanged, duplicate).
  Future<({Doc doc, String outcome})> uploadDocument(String filePath,
          {String folder = '', String? name}) =>
      _docsCall(() async {
        final form = FormData.fromMap({
          'folder': folder,
          if (name != null) 'name': name,
          'file': await MultipartFile.fromFile(filePath, filename: name),
        });
        final resp = await _dio.post('/api/documents',
            data: form,
            options: Options(sendTimeout: const Duration(minutes: 10)));
        final j = resp.data as Map<String, dynamic>;
        return (
          doc: Doc.fromJson(j['document'] as Map<String, dynamic>),
          outcome: j['outcome'] as String? ?? '',
        );
      });

  Future<Doc> moveDocument(int id, {String? folder, String? name}) =>
      _docsCall(() async {
        final resp = await _dio.patch('/api/documents/$id', data: {
          if (folder != null) 'folder': folder,
          if (name != null) 'name': name,
        });
        return Doc.fromJson((resp.data as Map<String, dynamic>)['document']
            as Map<String, dynamic>);
      });

  /// Makes version [rev] current again; the current one becomes a version.
  Future<void> restoreDocumentVersion(int id, int rev) => _docsCall(() async {
        await _dio.post('/api/documents/$id/restore', data: {'rev': rev});
      });

  /// Into the trash for 30 days; a WeChat file is only hidden.
  Future<void> deleteDocument(int id) => _docsCall(() async {
        await _dio.delete('/api/documents/$id');
      });

  Future<void> undeleteDocument(int id) => _docsCall(() async {
        await _dio.post('/api/documents/$id/undelete');
      });

  /// Copies a file of a project into 文档区 (`项目归档/<project>`), leaving
  /// the project's own file where it is. [source] is "import" for the
  /// one-off import list.
  Future<({Doc doc, String outcome})> archiveToDocuments(String path,
          {String source = docSourceProject}) =>
      _docsCall(() async {
        final resp = await _dio.post('/api/documents/archive',
            data: {'path': path, 'source': source});
        final j = resp.data as Map<String, dynamic>;
        return (
          doc: Doc.fromJson(j['document'] as Map<String, dynamic>),
          outcome: j['outcome'] as String? ?? '',
        );
      });

  /// The documents in the project folders on this computer, for archiving.
  Future<({List<DocCandidate> items, bool truncated})> importCandidates() =>
      _docsCall(() async {
        final resp = await _dio.get('/api/documents/import-candidates',
            options: Options(receiveTimeout: const Duration(minutes: 2)));
        final j = resp.data as Map<String, dynamic>;
        return (
          items: [
            for (final c in (j['candidates'] as List<dynamic>? ?? const []))
              DocCandidate.fromJson(c as Map<String, dynamic>)
          ],
          truncated: j['truncated'] == true,
        );
      });

  Future<List<WikiPage>> wikiPages({String query = '', String kind = ''}) =>
      _docsCall(() async {
        final resp = await _dio.get('/api/wiki', queryParameters: {
          if (query.isNotEmpty) 'q': query,
          if (kind.isNotEmpty) 'kind': kind,
          'limit': 500,
        });
        return [
          for (final p in ((resp.data as Map<String, dynamic>)['pages']
                  as List<dynamic>? ??
              const []))
            WikiPage.fromJson(p as Map<String, dynamic>)
        ];
      });

  Future<WikiPageView> wikiPage(String slug) => _docsCall(() async {
        final resp =
            await _dio.get('/api/wiki/page', queryParameters: {'slug': slug});
        return WikiPageView.fromJson(resp.data as Map<String, dynamic>);
      });

  Future<List<WikiRevision>> wikiHistory(String slug) => _docsCall(() async {
        final resp = await _dio
            .get('/api/wiki/history', queryParameters: {'slug': slug});
        return [
          for (final r in ((resp.data as Map<String, dynamic>)['revisions']
                  as List<dynamic>? ??
              const []))
            WikiRevision.fromJson(r as Map<String, dynamic>)
        ];
      });

  /// Writes a page; [baseRev] is the rev it was read at (0 for a new page).
  /// A page changed since is refused with status 409.
  Future<WikiPage> putWikiPage(WikiPage page, int baseRev) =>
      _docsCall(() async {
        final resp = await _dio.put('/api/wiki/page', data: {
          'slug': page.slug,
          'title': page.title,
          'kind': page.kind,
          'body': page.body,
          'sources': page.sources,
          'base_rev': baseRev,
        });
        final j = resp.data as Map<String, dynamic>;
        return WikiPage.fromJson((j['page'] ?? j) as Map<String, dynamic>);
      });

  Future<void> deleteWikiPage(String slug, int baseRev) => _docsCall(() async {
        await _dio.delete('/api/wiki/page',
            queryParameters: {'slug': slug, 'base_rev': baseRev});
      });

  /// The projects root's cleanup list (desktop app on this computer only).
  Future<({String root, List<ProjectRootItem> items})> projectRootReview() =>
      _docsCall(() async {
        final resp = await _dio.get('/api/documents/project-root');
        final j = resp.data as Map<String, dynamic>;
        return (
          root: j['root'] as String? ?? '',
          items: [
            for (final i in (j['items'] as List<dynamic>? ?? const []))
              ProjectRootItem.fromJson(i as Map<String, dynamic>)
          ],
        );
      });

  /// Removes an empty 新对话 folder of the projects root; its project is
  /// archived in the 项目名册.
  Future<void> removeEmptyChatFolder(String name) => _docsCall(() async {
        await _dio
            .post('/api/documents/project-root/remove', data: {'name': name});
      });

  /// Copies a file lying in the projects root into 文档区.
  Future<void> archiveRootFile(String name) => _docsCall(() async {
        await _dio
            .post('/api/documents/project-root/archive', data: {'name': name});
      });
}
