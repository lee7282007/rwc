import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../../documents/document_models.dart' show formatDocSize;
import '../../materials/material_models.dart';
import '../../services/api_service.dart';
import '../../theme/pb_theme.dart';
import '../material_actions.dart';
import '../reveal.dart';
import 'material_thumb.dart';
import 'video_page.dart';
import 'viewer_chrome.dart';

/// Waits until the node has something that plays here, saying how far it is.
/// It stops asking when [stopped] says nobody is waiting any more.
Future<void> waitForMaterial(
  ApiService api,
  int id,
  ValueChanged<int> onProgress, {
  required bool Function() stopped,
  Duration every = const Duration(seconds: 1),
}) async {
  while (true) {
    final percent = await api.materialPlayPercent(id);
    if (percent == null || stopped()) return;
    onProgress(percent);
    await Future<void>.delayed(every);
    if (stopped()) return;
  }
}

/// One material large, with the others a key away.
class MaterialViewer extends StatefulWidget {
  final ApiService api;
  final List<MaterialItem> items;
  final int initialIndex;

  /// The folders to offer when moving.
  final List<String> folders;
  final ValueChanged<MaterialItem> onChanged;
  final ValueChanged<MaterialItem> onDeleted;

  const MaterialViewer({
    super.key,
    required this.api,
    required this.items,
    required this.initialIndex,
    required this.folders,
    required this.onChanged,
    required this.onDeleted,
  });

  @override
  State<MaterialViewer> createState() => _MaterialViewerState();
}

class _MaterialViewerState extends State<MaterialViewer> {
  late final List<MaterialItem> _items = [...widget.items];
  late int _index = widget.initialIndex;
  late final _pages = PageController(initialPage: _index);
  final _focus = FocusNode();
  bool _showInfo = true;

  MaterialItem get _item => _items[_index];

  @override
  void dispose() {
    _pages.dispose();
    _focus.dispose();
    super.dispose();
  }

  void _goTo(int i) {
    if (i < 0 || i >= _items.length) return;
    _pages.animateToPage(i,
        duration: const Duration(milliseconds: 200), curve: Curves.easeInOut);
  }

  void _key(KeyEvent e) {
    if (e is! KeyDownEvent) return;
    if (e.logicalKey == LogicalKeyboardKey.arrowLeft) _goTo(_index - 1);
    if (e.logicalKey == LogicalKeyboardKey.arrowRight) _goTo(_index + 1);
    if (e.logicalKey == LogicalKeyboardKey.escape) Navigator.pop(context);
  }

  Future<void> _move() async {
    final i = _index;
    final now = await moveMaterialAsking(
        context, widget.api, _items[i], widget.folders);
    if (now == null || !mounted) return;
    setState(() => _items[i] = now);
    widget.onChanged(now);
  }

  Future<void> _delete() async {
    final item = _item;
    if (!await deleteMaterialAsking(context, widget.api, item) || !mounted) {
      return;
    }
    widget.onDeleted(item);
    Navigator.pop(context);
  }

  void _toggleInfo() => setState(() => _showInfo = !_showInfo);

  Widget _page(MaterialItem m) {
    void openElsewhere() => openMaterialFile(context, widget.api, m);
    if (!m.isImage) {
      return VideoPage(
        key: ValueKey('material-${m.id}'),
        url: widget.api.materialPlayUrl(m),
        posterUrl: widget.api.materialThumbUrl(m),
        poster: m.isAudio
            ? const Padding(
                padding: EdgeInsets.only(bottom: 240), // clear of the button
                child: Icon(Icons.graphic_eq_rounded,
                    color: PbColors.text3, size: 160),
              )
            : null,
        headers: widget.api.mediaHeaders,
        prepare: (progress) => waitForMaterial(widget.api, m.id, progress,
            stopped: () => !mounted || _item.id != m.id),
        onOpenElsewhere: openElsewhere,
        controlsVisible: _showInfo,
        onTap: _toggleInfo,
      );
    }
    return GestureDetector(
      onTap: _toggleInfo,
      child: InteractiveViewer(
        minScale: 1,
        maxScale: 5,
        child: Center(
          child: Image.network(
            widget.api.materialFileUrl(m),
            headers: widget.api.mediaHeaders,
            fit: BoxFit.contain,
            loadingBuilder: (_, child, progress) => progress == null
                ? child
                : const CircularProgressIndicator(
                    color: PbColors.cyan, strokeWidth: 2),
            // Not every format can be drawn here (SVG): its cover instead.
            errorBuilder: (_, __, ___) => Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                Flexible(
                  child: Image.network(
                    widget.api.materialThumbUrl(m),
                    headers: widget.api.mediaHeaders,
                    errorBuilder: (_, __, ___) => Icon(materialIcon(m.kind),
                        color: PbColors.text3, size: 64),
                  ),
                ),
                const SizedBox(height: 10),
                TextButton(
                    onPressed: openElsewhere, child: const Text('用默认程序打开')),
              ],
            ),
          ),
        ),
      ),
    );
  }

  Widget _button(IconData icon, String tooltip, VoidCallback onTap) => Padding(
        padding: const EdgeInsets.only(left: 10),
        child: IconButton(
          tooltip: tooltip,
          style: IconButton.styleFrom(
            fixedSize: const Size(44, 44),
            backgroundColor: kViewerChrome,
            side: const BorderSide(color: PbColors.hairline),
          ),
          icon: Icon(icon, color: PbColors.text, size: 20),
          onPressed: onTap,
        ),
      );

  Widget _top() => Container(
        decoration: BoxDecoration(
          gradient: LinearGradient(
            begin: Alignment.topCenter,
            end: Alignment.bottomCenter,
            colors: [viewerFade(0.8), viewerFade(0)],
          ),
        ),
        // The window has no title bar: its buttons sit above.
        padding: const EdgeInsets.fromLTRB(10, 34, 20, 32),
        child: Row(
          children: [
            _button(Icons.arrow_back_rounded, '返回', () {
              Navigator.pop(context);
            }),
            const SizedBox(width: 14),
            Expanded(
              child: Text(
                _item.name,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(
                    color: PbColors.text,
                    fontSize: 14,
                    fontWeight: FontWeight.w600),
              ),
            ),
            _button(Icons.folder_open_rounded, revealLabel(), () {
              openMaterialFile(context, widget.api, _item, reveal: true);
            }),
            _button(Icons.open_in_new_rounded, '用默认程序打开', () {
              openMaterialFile(context, widget.api, _item);
            }),
            _button(Icons.drive_file_rename_outline_rounded, '改名或移动', _move),
            _button(Icons.delete_outline_rounded, '删除', _delete),
            const SizedBox(width: 12),
            Text('${_index + 1} / ${_items.length}', style: kViewerInfoText),
          ],
        ),
      );

  Widget _bottom() {
    final m = _item;
    return Container(
      decoration: BoxDecoration(
        gradient: LinearGradient(
          begin: Alignment.bottomCenter,
          end: Alignment.topCenter,
          colors: [viewerFade(0.9), viewerFade(0)],
        ),
      ),
      padding: const EdgeInsets.fromLTRB(28, 40, 28, 20),
      child: Text(
        [
          m.place,
          if (m.width > 0) '${m.width} x ${m.height}',
          if (m.durationMs > 0) formatMediaLength(m.durationMs),
          formatDocSize(m.size),
        ].join('    '),
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
        style: kViewerInfoText,
      ),
    );
  }

  @override
  Widget build(BuildContext context) => Scaffold(
        backgroundColor: PbColors.bg,
        body: KeyboardListener(
          focusNode: _focus,
          autofocus: true,
          onKeyEvent: _key,
          child: Stack(
            children: [
              PageView.builder(
                controller: _pages,
                itemCount: _items.length,
                onPageChanged: (i) => setState(() => _index = i),
                itemBuilder: (_, i) => _page(_items[i]),
              ),
              if (_showInfo) ...[
                Positioned(top: 0, left: 0, right: 0, child: _top()),
                Positioned(
                    bottom: 0,
                    left: 0,
                    right: 0,
                    child: IgnorePointer(child: _bottom())),
                if (_index > 0)
                  Positioned(
                    left: 12,
                    top: 0,
                    bottom: 0,
                    child: Center(
                      child: ViewerArrowButton(
                          icon: Icons.chevron_left_rounded,
                          onTap: () => _goTo(_index - 1)),
                    ),
                  ),
                if (_index < _items.length - 1)
                  Positioned(
                    right: 12,
                    top: 0,
                    bottom: 0,
                    child: Center(
                      child: ViewerArrowButton(
                          icon: Icons.chevron_right_rounded,
                          onTap: () => _goTo(_index + 1)),
                    ),
                  ),
              ],
            ],
          ),
        ),
      );
}
