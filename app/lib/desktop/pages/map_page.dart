import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:webview_flutter/webview_flutter.dart';
import 'package:window_manager/window_manager.dart';

import '../../models/photo.dart';
import '../../services/api_service.dart';
import '../../theme/pb_theme.dart';
import '../widgets/server_photo_viewer.dart';

/// The page's side padding, as on the other pages.
const double _kSidePadding = 36;

/// The map frame behind the tiles, from the design.
const _mapBg = Color(0xFF0E1626);

const _pageTitle = TextStyle(
  color: PbColors.text,
  fontSize: 30,
  height: 38 / 30,
  letterSpacing: 0.5,
  fontWeight: FontWeight.w700,
);
const _pageSubtitle =
    TextStyle(color: PbColors.text2, fontSize: 13, height: 18 / 13);

/// Photos on a map, grouped into places.
///
/// The map itself is a Leaflet page in a WebView rather than a Flutter widget:
/// a slippy map means tile loading, pan/zoom inertia and marker clustering,
/// all of which Leaflet already does well, and webview_flutter supports macOS
/// through WKWebView. Tiles and the Leaflet library come from the network, so
/// the page degrades to an explanatory message when offline.
class MapPage extends StatefulWidget {
  final ApiService api;
  const MapPage({super.key, required this.api});

  @override
  State<MapPage> createState() => _MapPageState();
}

class _MapPageState extends State<MapPage> {
  late final WebViewController _controller;
  bool _mapReady = false;
  String? _error;

  List<Place> _places = [];
  int _locatedTotal = 0;

  // Photos of the place the user tapped.
  Place? _selected;
  List<Photo> _selectedPhotos = [];
  bool _loadingPhotos = false;

  @override
  void initState() {
    super.initState();
    _controller = WebViewController()
      ..setJavaScriptMode(JavaScriptMode.unrestricted)
      ..addJavaScriptChannel('RWC', onMessageReceived: _onMapMessage)
      ..setNavigationDelegate(NavigationDelegate(
        onPageFinished: (_) => _pushPlacesToMap(),
        onWebResourceError: (e) {
          if (mounted && !_mapReady) {
            setState(() => _error = e.description);
          }
        },
      ))
      ..loadHtmlString(_mapHtml);
    _loadPlaces();
  }

  Future<void> _loadPlaces() async {
    try {
      // One coarse pass: 75-ish clusters for a 12k library, which is the right
      // density for an overview and cheap enough to refresh on demand.
      final result = await widget.api.getPlaces(cell: 0.5);
      if (!mounted) return;
      setState(() {
        _places = result.places;
        _locatedTotal = result.locatedTotal;
      });
      _pushPlacesToMap();
    } catch (e) {
      if (mounted) setState(() => _error = '$e');
    }
  }

  /// Hand the clusters to the JS side. Safe to call before the page has
  /// finished loading — the map re-asks on load.
  Future<void> _pushPlacesToMap() async {
    if (_places.isEmpty) return;
    final payload = jsonEncode([
      for (final p in _places)
        {
          'lat': p.latitude,
          'lon': p.longitude,
          'count': p.count,
          'minLat': p.minLatitude,
          'maxLat': p.maxLatitude,
          'minLon': p.minLongitude,
          'maxLon': p.maxLongitude,
        }
    ]);
    try {
      await _controller.runJavaScript('window.setPlaces($payload)');
      if (mounted) setState(() => _mapReady = true);
    } catch (_) {
      // Page not ready yet; onPageFinished will retry.
    }
  }

  void _onMapMessage(JavaScriptMessage message) {
    final data = jsonDecode(message.message) as Map<String, dynamic>;
    if (data['type'] == 'placeTapped') {
      final i = (data['index'] as num).toInt();
      if (i >= 0 && i < _places.length) _openPlace(_places[i]);
    }
  }

  Future<void> _openPlace(Place place) async {
    setState(() {
      _selected = place;
      _selectedPhotos = [];
      _loadingPhotos = true;
    });
    try {
      // Pad the box slightly so photos exactly on the edge aren't missed.
      const pad = 0.001;
      final photos = await widget.api.getPhotosInBounds(
        minLat: place.minLatitude - pad,
        maxLat: place.maxLatitude + pad,
        minLon: place.minLongitude - pad,
        maxLon: place.maxLongitude + pad,
        limit: 300,
      );
      if (!mounted) return;
      setState(() {
        _selectedPhotos = photos;
        _loadingPhotos = false;
      });
    } catch (_) {
      if (mounted) setState(() => _loadingPhotos = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final showMap = !(_error != null && !_mapReady);
    return DecoratedBox(
      decoration: const BoxDecoration(color: PbColors.bg),
      child: Column(
        children: [
          _header(),
          Expanded(
            child: Padding(
              padding: const EdgeInsets.fromLTRB(
                  _kSidePadding, 0, _kSidePadding, 48),
              // The hairline goes on top, so the web view cannot cover it.
              child: Container(
                decoration: BoxDecoration(
                  color: _mapBg,
                  borderRadius: BorderRadius.circular(PbRadii.card),
                ),
                foregroundDecoration: BoxDecoration(
                  borderRadius: BorderRadius.circular(PbRadii.card),
                  border: Border.all(color: PbColors.hairline),
                ),
                child: ClipRRect(
                  borderRadius: BorderRadius.circular(PbRadii.card),
                  child: Stack(
                    children: [
                      if (showMap)
                        WebViewWidget(controller: _controller)
                      else
                        _offlineNotice(),
                      if (showMap && _places.isNotEmpty)
                        const Positioned(
                            left: 16, bottom: 16, child: _Legend()),
                      if (_selected != null) _placeSheet(),
                    ],
                  ),
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }

  Widget _header() => Padding(
        padding:
            const EdgeInsets.fromLTRB(_kSidePadding, 28, _kSidePadding, 22),
        child: SizedBox(
          height: 60,
          child: Row(
            children: [
              Column(
                mainAxisAlignment: MainAxisAlignment.center,
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  const Text('地图', maxLines: 1, style: _pageTitle),
                  const SizedBox(height: 4),
                  Text(
                    _locatedTotal > 0
                        ? '$_locatedTotal 张有位置信息 · ${_places.length} 个地点'
                        : '正在读取…',
                    maxLines: 1,
                    style: _pageSubtitle,
                  ),
                ],
              ),
              const Expanded(child: DragToMoveArea(child: SizedBox.expand())),
              IconButton(
                tooltip: '刷新',
                onPressed: _loadPlaces,
                icon: const Icon(Icons.refresh_rounded, size: 20),
                style: IconButton.styleFrom(
                  foregroundColor: PbColors.text,
                  backgroundColor: PbColors.surface,
                  fixedSize: const Size(44, 44),
                  side: const BorderSide(color: PbColors.hairline),
                ),
              ),
            ],
          ),
        ),
      );

  Widget _offlineNotice() => Center(
        child: Padding(
          padding: const EdgeInsets.all(40),
          child: Column(
            mainAxisAlignment: MainAxisAlignment.center,
            children: [
              const Icon(Icons.public_off_rounded,
                  size: 40, color: PbColors.text3),
              const SizedBox(height: 14),
              const Text('地图底图需要联网才能显示',
                  style: TextStyle(
                      color: PbColors.text,
                      fontSize: 16,
                      height: 22 / 16,
                      fontWeight: FontWeight.w700)),
              const SizedBox(height: 6),
              const Text(
                '你的照片和位置信息都在本机,不受影响。'
                '联网后点右上角刷新即可。',
                textAlign: TextAlign.center,
                style: TextStyle(color: PbColors.text2, fontSize: 13),
              ),
              if (_places.isNotEmpty) ...[
                const SizedBox(height: 20),
                // Still useful offline: the place list without a basemap.
                Text('已识别 ${_places.length} 个地点,可直接点开:',
                    style:
                        const TextStyle(color: PbColors.text2, fontSize: 13)),
                const SizedBox(height: 10),
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  alignment: WrapAlignment.center,
                  children: [
                    for (final p in _places.take(12))
                      ActionChip(
                        label: Text('${p.count} 张'),
                        labelStyle: const TextStyle(
                            fontFamily: PbFonts.mono,
                            fontFamilyFallback: PbFonts.monoFallback,
                            color: PbColors.amber,
                            fontSize: 12,
                            fontWeight: FontWeight.w600),
                        backgroundColor: PbColors.amberTint,
                        side: const BorderSide(color: PbColors.amberTintBorder),
                        onPressed: () => _openPlace(p),
                      ),
                  ],
                ),
              ],
            ],
          ),
        ),
      );

  /// The tapped place, as a surface card over the right of the map.
  Widget _placeSheet() {
    final place = _selected!;
    return Positioned(
      top: 16,
      right: 16,
      bottom: 16,
      width: 320,
      child: Container(
        decoration: BoxDecoration(
          color: PbColors.surface,
          borderRadius: BorderRadius.circular(PbRadii.card),
          border: Border.all(color: PbColors.hairline),
          boxShadow: const [
            BoxShadow(color: Color(0x4D000000), blurRadius: 32),
          ],
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(18, 14, 8, 12),
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        const SizedBox(height: 4),
                        Text('${place.count} 张照片',
                            style: const TextStyle(
                                color: PbColors.text,
                                fontSize: 22,
                                height: 30 / 22,
                                fontWeight: FontWeight.w700)),
                        const SizedBox(height: 4),
                        Text(
                          '${place.latitude.toStringAsFixed(4)}, '
                          '${place.longitude.toStringAsFixed(4)}',
                          style: const TextStyle(
                              color: PbColors.text2,
                              fontFamily: PbFonts.mono,
                              fontFamilyFallback: PbFonts.monoFallback,
                              fontSize: 12),
                        ),
                      ],
                    ),
                  ),
                  IconButton(
                    onPressed: () => setState(() => _selected = null),
                    icon: const Icon(Icons.close_rounded, size: 20),
                    style: IconButton.styleFrom(
                      foregroundColor: PbColors.text2,
                      fixedSize: const Size(44, 44),
                    ),
                  ),
                ],
              ),
            ),
            Expanded(
              child: _loadingPhotos
                  ? const Center(
                      child: SizedBox(
                        width: 22,
                        height: 22,
                        child: CircularProgressIndicator(strokeWidth: 2.4),
                      ),
                    )
                  : GridView.builder(
                      padding: const EdgeInsets.fromLTRB(18, 0, 18, 18),
                      gridDelegate:
                          const SliverGridDelegateWithFixedCrossAxisCount(
                        crossAxisCount: 3,
                        mainAxisSpacing: 4,
                        crossAxisSpacing: 4,
                      ),
                      itemCount: _selectedPhotos.length,
                      itemBuilder: (ctx, i) => _thumb(i),
                    ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _thumb(int i) {
    final photo = _selectedPhotos[i];
    return GestureDetector(
      onTap: () => Navigator.of(context).push(
        MaterialPageRoute(
          builder: (_) => ServerPhotoViewer(
            api: widget.api,
            photos: _selectedPhotos,
            initialIndex: i,
          ),
        ),
      ),
      child: ClipRRect(
        borderRadius: BorderRadius.circular(8),
        child: Stack(
          fit: StackFit.expand,
          children: [
            const ColoredBox(color: PbColors.surface2),
            Image.network(
              widget.api.thumbUrl(photo.id, 'thumb'),
              headers: widget.api.mediaHeaders,
              fit: BoxFit.cover,
              errorBuilder: (_, __, ___) => const ColoredBox(
                color: PbColors.surface2,
                child: Icon(Icons.broken_image_outlined,
                    color: PbColors.text3, size: 18),
              ),
            ),
            if (photo.isVideo)
              Positioned(
                left: 5,
                bottom: 5,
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

/// What the circles mean, bottom left on the map.
class _Legend extends StatelessWidget {
  const _Legend();

  @override
  Widget build(BuildContext context) {
    return Container(
      height: 32,
      padding: const EdgeInsets.symmetric(horizontal: 12),
      decoration: BoxDecoration(
        color: const Color(0xDB161F32),
        borderRadius: BorderRadius.circular(16),
        border: Border.all(color: const Color(0x17FFFFFF)),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Container(
            width: 8,
            height: 8,
            decoration: const BoxDecoration(
                color: PbColors.amber, shape: BoxShape.circle),
          ),
          const SizedBox(width: 8),
          const Text('圈越大，照片越多',
              style: TextStyle(color: PbColors.text2, fontSize: 12)),
        ],
      ),
    );
  }
}

/// Leaflet page. Markers are sized by photo count and report taps back over the
/// `RWC` JavaScript channel.
const String _mapHtml = r'''
<!DOCTYPE html>
<html>
<head>
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<link rel="stylesheet" href="https://unpkg.com/leaflet@1.9.4/dist/leaflet.css"/>
<script src="https://unpkg.com/leaflet@1.9.4/dist/leaflet.js"></script>
<style>
  html, body, #map { height: 100%; margin: 0; background: #0E1626; }
  .leaflet-container {
    background: #0E1626; font: 12px -apple-system, 'PingFang SC', sans-serif;
  }
  /* OSM's light tiles turned dark: inverted to grey, then let the frame's
     blue-black show through so roads and labels stay legible but quiet. */
  .leaflet-tile-pane {
    filter: invert(1) grayscale(1) brightness(1.1) contrast(1.05);
    opacity: 0.6;
  }
  .leaflet-bar {
    border: 1px solid rgba(255,255,255,0.07) !important;
    border-radius: 14px; overflow: hidden; box-shadow: none !important;
  }
  .leaflet-bar a, .leaflet-bar a:hover {
    background: #121A2B; color: #EEF2F8;
    border-bottom-color: rgba(255,255,255,0.07);
    width: 34px; height: 34px; line-height: 34px;
  }
  .leaflet-bar a:hover { background: #1A2438; }
  .leaflet-control-attribution {
    background: rgba(10,16,28,0.72) !important; color: #7C89A1;
    border-top-left-radius: 8px;
  }
  .leaflet-control-attribution a { color: #A3AEC2; }
  .pin {
    box-sizing: border-box;
    background: rgba(52,41,28,0.94); color: #FFB454;
    border: 2px solid rgba(255,180,84,0.55);
    border-radius: 999px; font: 600 11.5px Menlo, ui-monospace, monospace;
    display: flex; align-items: center; justify-content: center;
    box-shadow: 0 0 18px rgba(255,180,84,0.28); cursor: pointer;
    transition: background .15s, color .15s;
  }
  .pin:hover { background: #FFB454; color: #201503; border-color: #FFE0B0; }
</style>
</head>
<body>
<div id="map"></div>
<script>
  var map = L.map('map', { zoomControl: true }).setView([35, 105], 3);
  L.tileLayer('https://tile.openstreetmap.org/{z}/{x}/{y}.png', {
    maxZoom: 19,
    attribution: '&copy; OpenStreetMap'
  }).addTo(map);

  var layer = L.layerGroup().addTo(map);

  window.setPlaces = function (places) {
    layer.clearLayers();
    if (!places.length) return;
    var bounds = [];
    places.forEach(function (p, i) {
      // Scale the pin with the photo count so big places read as big.
      var size = Math.max(28, Math.min(64, 24 + Math.log10(p.count + 1) * 16));
      var label = p.count > 999 ? Math.round(p.count / 1000) + 'k' : p.count;
      var icon = L.divIcon({
        html: '<div class="pin" style="width:' + size + 'px;height:' + size +
              'px">' + label + '</div>',
        className: '', iconSize: [size, size], iconAnchor: [size / 2, size / 2]
      });
      L.marker([p.lat, p.lon], { icon: icon })
        .addTo(layer)
        .on('click', function () {
          RWC.postMessage(JSON.stringify({ type: 'placeTapped', index: i }));
        });
      bounds.push([p.lat, p.lon]);
    });
    if (bounds.length > 1) {
      map.fitBounds(bounds, { padding: [50, 50] });
    } else {
      map.setView(bounds[0], 10);
    }
  };
</script>
</body>
</html>
''';
