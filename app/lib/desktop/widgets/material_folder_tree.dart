import 'package:flutter/material.dart';

import '../../materials/material_models.dart';
import '../../theme/pb_theme.dart';

/// The folders on the left of 素材: 全部素材, the folders as they are on the
/// disk, and the trash.
class MaterialFolderTree extends StatefulWidget {
  final MaterialFolderNode root;

  /// The folder shown ('' is all), or null while the trash is.
  final String? selected;
  final bool trash;
  final ValueChanged<String> onPick;
  final VoidCallback onPickTrash;

  /// A right click on a folder, and where on the screen.
  final void Function(String folder, Offset at) onMenu;

  const MaterialFolderTree({
    super.key,
    required this.root,
    required this.selected,
    required this.trash,
    required this.onPick,
    required this.onPickTrash,
    required this.onMenu,
  });

  @override
  State<MaterialFolderTree> createState() => _MaterialFolderTreeState();
}

class _MaterialFolderTreeState extends State<MaterialFolderTree> {
  /// The folders showing what is in them. The first level always shows.
  final Set<String> _open = {};

  /// The rows to show, each with how deep it is.
  List<(MaterialFolderNode, int)> _rows() {
    final out = <(MaterialFolderNode, int)>[];
    void add(MaterialFolderNode n, int depth) {
      for (final c in n.children) {
        out.add((c, depth));
        if (_open.contains(c.path)) add(c, depth + 1);
      }
    }

    add(widget.root, 0);
    return out;
  }

  @override
  Widget build(BuildContext context) {
    final rows = _rows();
    return ListView.builder(
      padding: const EdgeInsets.fromLTRB(26, 0, 0, 40),
      itemCount: rows.length + 2,
      itemBuilder: (_, i) {
        if (i == 0) {
          return _row(
            label: '全部素材',
            icon: Icons.perm_media_outlined,
            on: widget.selected == '',
            count: widget.root.total,
            onTap: () => widget.onPick(''),
            onMenu: (at) => widget.onMenu('', at),
          );
        }
        if (i == rows.length + 1) {
          return Padding(
            padding: const EdgeInsets.only(top: 10),
            child: _row(
              label: '回收站',
              icon: Icons.delete_outline_rounded,
              on: widget.trash,
              onTap: widget.onPickTrash,
            ),
          );
        }
        final (n, depth) = rows[i - 1];
        return _row(
          label: n.name,
          icon: Icons.folder_outlined,
          on: widget.selected == n.path,
          count: n.total,
          depth: depth,
          open: n.children.isEmpty ? null : _open.contains(n.path),
          onToggle: () => setState(() => _open.contains(n.path)
              ? _open.remove(n.path)
              : _open.add(n.path)),
          onTap: () {
            setState(() => _open.add(n.path));
            widget.onPick(n.path);
          },
          onMenu: (at) => widget.onMenu(n.path, at),
        );
      },
    );
  }

  Widget _row({
    required String label,
    required IconData icon,
    required bool on,
    required VoidCallback onTap,
    int? count,
    int depth = 0,
    bool? open,
    VoidCallback? onToggle,
    ValueChanged<Offset>? onMenu,
  }) =>
      Padding(
        padding: EdgeInsets.only(left: 14.0 * depth, bottom: 2),
        child: Material(
          color: on ? PbColors.surface2 : Colors.transparent,
          borderRadius: BorderRadius.circular(10),
          child: InkWell(
            borderRadius: BorderRadius.circular(10),
            onTap: onTap,
            onSecondaryTapUp:
                onMenu == null ? null : (d) => onMenu(d.globalPosition),
            child: Padding(
              padding: const EdgeInsets.fromLTRB(4, 0, 10, 0),
              child: Row(
                children: [
                  if (open == null)
                    const SizedBox(width: 24, height: 36)
                  else
                    InkResponse(
                      onTap: onToggle,
                      radius: 16,
                      child: SizedBox(
                        width: 24,
                        height: 36,
                        child: Icon(
                          open
                              ? Icons.expand_more_rounded
                              : Icons.chevron_right_rounded,
                          size: 18,
                          color: PbColors.text3,
                          semanticLabel: open ? '收起 $label' : '展开 $label',
                        ),
                      ),
                    ),
                  Icon(icon,
                      size: 16, color: on ? PbColors.amber : PbColors.text2),
                  const SizedBox(width: 8),
                  Expanded(
                    child: Text(
                      label,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        color: on ? PbColors.text : PbColors.text2,
                        fontSize: 13.5,
                        fontWeight: on ? FontWeight.w600 : null,
                      ),
                    ),
                  ),
                  if (count != null)
                    Text('$count',
                        style: const TextStyle(
                            color: PbColors.text3, fontSize: 12)),
                ],
              ),
            ),
          ),
        ),
      );
}
