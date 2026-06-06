import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:image_picker/image_picker.dart';

import '../../app_providers.dart';
import 'manager_api_client.dart';

class ManagerTasksScreen extends ConsumerStatefulWidget {
  const ManagerTasksScreen({super.key});

  @override
  ConsumerState<ManagerTasksScreen> createState() => _ManagerTasksScreenState();
}

class _ManagerTasksScreenState extends ConsumerState<ManagerTasksScreen> {
  final _emailController = TextEditingController();
  final _passwordController = TextEditingController();
  final _outletController = TextEditingController();
  final _assigneeController = TextEditingController();
  final _titleController = TextEditingController();
  final _detailController = TextEditingController();
  final _alertController = TextEditingController();
  final _picker = ImagePicker();

  List<ManagerTask> _tasks = [];
  ManagerTask? _selectedTask;
  String _status = 'OPEN';
  XFile? _attachment;
  bool _loading = false;
  String? _error;
  String? _message;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) => _refreshIfSignedIn());
  }

  @override
  void dispose() {
    _emailController.dispose();
    _passwordController.dispose();
    _outletController.dispose();
    _assigneeController.dispose();
    _titleController.dispose();
    _detailController.dispose();
    _alertController.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: const Text('Manager Tasks'),
        actions: [
          IconButton(
            tooltip: 'Refresh',
            onPressed: _loading ? null : _refresh,
            icon: const Icon(Icons.refresh),
          ),
        ],
      ),
      body: SafeArea(
        child: RefreshIndicator(
          onRefresh: _refresh,
          child: ListView(
            padding: const EdgeInsets.all(16),
            children: [
              _ManagerSignInPanel(
                emailController: _emailController,
                passwordController: _passwordController,
                onSignIn: _loading ? null : _signIn,
              ),
              const SizedBox(height: 16),
              if (_message != null) _InfoBanner(message: _message!),
              if (_error != null) _ErrorBanner(message: _error!),
              const SizedBox(height: 8),
              _TaskFilters(
                outletController: _outletController,
                status: _status,
                onStatusChanged: (status) {
                  setState(() => _status = status);
                  _refresh();
                },
                onApply: _loading ? null : _refresh,
              ),
              const SizedBox(height: 16),
              _CreateTaskPanel(
                outletController: _outletController,
                assigneeController: _assigneeController,
                titleController: _titleController,
                detailController: _detailController,
                alertController: _alertController,
                attachment: _attachment,
                loading: _loading,
                onPickCamera: _loading
                    ? null
                    : () => _pickAttachment(ImageSource.camera),
                onPickGallery: _loading
                    ? null
                    : () => _pickAttachment(ImageSource.gallery),
                onClearAttachment: _loading
                    ? null
                    : () => setState(() => _attachment = null),
                onCreate: _loading ? null : _createTask,
              ),
              const SizedBox(height: 16),
              LayoutBuilder(
                builder: (context, constraints) {
                  final list = _TaskList(
                    tasks: _tasks,
                    selectedTaskId: _selectedTask?.id,
                    onOpen: _loading
                        ? null
                        : (task) => setState(() => _selectedTask = task),
                  );
                  final detail = _TaskDetailPanel(
                    task: _selectedTask,
                    onComplete: _loading ? null : _completeTask,
                    onCancel: _loading ? null : _cancelTask,
                  );

                  if (constraints.maxWidth < 900) {
                    return Column(
                      children: [list, const SizedBox(height: 16), detail],
                    );
                  }

                  return Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Expanded(child: list),
                      const SizedBox(width: 16),
                      Expanded(child: detail),
                    ],
                  );
                },
              ),
            ],
          ),
        ),
      ),
    );
  }

  Future<void> _refreshIfSignedIn() async {
    final token = await ref.read(tokenStoreProvider).readUserAccessToken();
    if (token != null && token.trim().isNotEmpty) {
      await _refresh();
    }
  }

  Future<void> _signIn() async {
    await _runAction(() async {
      final tokenPair = await ref
          .read(userAuthClientProvider)
          .login(
            email: _emailController.text.trim(),
            password: _passwordController.text,
          );
      await ref
          .read(tokenStoreProvider)
          .saveUserSession(
            accessToken: tokenPair.accessToken,
            refreshToken: tokenPair.refreshToken,
          );
      _message = 'Signed in.';
      await _loadTasks();
    });
  }

  Future<void> _refresh() async {
    await _runAction(_loadTasks);
  }

  Future<void> _loadTasks() async {
    final feed = await ref
        .read(managerApiClientProvider)
        .listTasks(outletId: _outletController.text, status: _status);
    if (!mounted) {
      return;
    }
    setState(() {
      _tasks = feed.tasks;
      if (_selectedTask != null &&
          !_tasks.any((task) => task.id == _selectedTask!.id)) {
        _selectedTask = null;
      }
    });
  }

  Future<void> _pickAttachment(ImageSource source) async {
    final image = await _picker.pickImage(source: source, imageQuality: 80);
    if (image == null || !mounted) {
      return;
    }
    setState(() => _attachment = image);
  }

  Future<void> _createTask() async {
    await _runAction(() async {
      final attachment = _attachment;
      final filename = attachment == null ? null : _attachmentName(attachment);
      final contentType = attachment?.mimeType ?? 'image/jpeg';
      final result = await ref
          .read(managerApiClientProvider)
          .createTask(
            outletId: _outletController.text,
            assigneeStaffId: _assigneeController.text,
            title: _titleController.text,
            detail: _detailController.text,
            alertId: _alertController.text,
            filename: filename,
            contentType: attachment == null ? null : contentType,
          );

      if (attachment != null && result.upload != null) {
        await ref
            .read(managerApiClientProvider)
            .uploadAttachment(
              upload: result.upload!,
              bytes: await attachment.readAsBytes(),
            );
      }

      _message = attachment == null
          ? 'Task created.'
          : 'Task created and photo uploaded.';
      _titleController.clear();
      _detailController.clear();
      _alertController.clear();
      _attachment = null;
      await _loadTasks();
      if (mounted) {
        setState(() => _selectedTask = result.task);
      }
    });
  }

  Future<void> _completeTask() async {
    final task = _selectedTask;
    if (task == null) {
      _setError('Select a task first.');
      return;
    }
    await _runAction(() async {
      final updated = await ref
          .read(managerApiClientProvider)
          .completeTask(task.id);
      _message = 'Task completed.';
      await _loadTasks();
      if (mounted) {
        setState(() => _selectedTask = updated);
      }
    });
  }

  Future<void> _cancelTask() async {
    final task = _selectedTask;
    if (task == null) {
      _setError('Select a task first.');
      return;
    }
    await _runAction(() async {
      final updated = await ref
          .read(managerApiClientProvider)
          .cancelTask(task.id);
      _message = 'Task cancelled.';
      await _loadTasks();
      if (mounted) {
        setState(() => _selectedTask = updated);
      }
    });
  }

  Future<void> _runAction(Future<void> Function() action) async {
    setState(() {
      _loading = true;
      _error = null;
      _message = null;
    });
    try {
      await action();
    } on Object catch (error) {
      _setError(error.toString().replaceFirst('Exception: ', ''));
    } finally {
      if (mounted) {
        setState(() => _loading = false);
      }
    }
  }

  void _setError(String message) {
    if (!mounted) {
      return;
    }
    setState(() {
      _error = message;
      _message = null;
    });
  }
}

class _ManagerSignInPanel extends StatelessWidget {
  const _ManagerSignInPanel({
    required this.emailController,
    required this.passwordController,
    required this.onSignIn,
  });

  final TextEditingController emailController;
  final TextEditingController passwordController;
  final VoidCallback? onSignIn;

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: BoxDecoration(
        border: Border.all(color: Theme.of(context).dividerColor),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Wrap(
          spacing: 12,
          runSpacing: 12,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            SizedBox(
              width: 260,
              child: TextField(
                controller: emailController,
                decoration: const InputDecoration(labelText: 'Manager email'),
                keyboardType: TextInputType.emailAddress,
              ),
            ),
            SizedBox(
              width: 180,
              child: TextField(
                controller: passwordController,
                decoration: const InputDecoration(labelText: 'Password'),
                obscureText: true,
              ),
            ),
            FilledButton.icon(
              onPressed: onSignIn,
              icon: const Icon(Icons.login),
              label: const Text('Sign in'),
            ),
          ],
        ),
      ),
    );
  }
}

class _TaskFilters extends StatelessWidget {
  const _TaskFilters({
    required this.outletController,
    required this.status,
    required this.onStatusChanged,
    required this.onApply,
  });

  final TextEditingController outletController;
  final String status;
  final ValueChanged<String> onStatusChanged;
  final VoidCallback? onApply;

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: BoxDecoration(
        border: Border.all(color: Theme.of(context).dividerColor),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Wrap(
          spacing: 12,
          runSpacing: 12,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            SizedBox(
              width: 320,
              child: TextField(
                controller: outletController,
                decoration: const InputDecoration(
                  labelText: 'Outlet ID',
                  prefixIcon: Icon(Icons.storefront_outlined),
                ),
              ),
            ),
            SegmentedButton<String>(
              segments: const [
                ButtonSegment(value: 'OPEN', label: Text('Open')),
                ButtonSegment(value: 'DONE', label: Text('Done')),
                ButtonSegment(value: 'CANCELLED', label: Text('Cancelled')),
              ],
              selected: {status},
              onSelectionChanged: (selected) {
                onStatusChanged(selected.single);
              },
            ),
            OutlinedButton.icon(
              onPressed: onApply,
              icon: const Icon(Icons.filter_alt_outlined),
              label: const Text('Apply'),
            ),
          ],
        ),
      ),
    );
  }
}

class _CreateTaskPanel extends StatelessWidget {
  const _CreateTaskPanel({
    required this.outletController,
    required this.assigneeController,
    required this.titleController,
    required this.detailController,
    required this.alertController,
    required this.attachment,
    required this.loading,
    required this.onPickCamera,
    required this.onPickGallery,
    required this.onClearAttachment,
    required this.onCreate,
  });

  final TextEditingController outletController;
  final TextEditingController assigneeController;
  final TextEditingController titleController;
  final TextEditingController detailController;
  final TextEditingController alertController;
  final XFile? attachment;
  final bool loading;
  final VoidCallback? onPickCamera;
  final VoidCallback? onPickGallery;
  final VoidCallback? onClearAttachment;
  final VoidCallback? onCreate;

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: BoxDecoration(
        border: Border.all(color: Theme.of(context).dividerColor),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text('Create task', style: Theme.of(context).textTheme.titleLarge),
            const SizedBox(height: 12),
            Wrap(
              spacing: 12,
              runSpacing: 12,
              children: [
                SizedBox(
                  width: 320,
                  child: TextField(
                    controller: assigneeController,
                    decoration: const InputDecoration(
                      labelText: 'Assignee staff ID',
                      prefixIcon: Icon(Icons.badge_outlined),
                    ),
                  ),
                ),
                SizedBox(
                  width: 320,
                  child: TextField(
                    controller: alertController,
                    decoration: const InputDecoration(
                      labelText: 'Source alert ID',
                      prefixIcon: Icon(Icons.warning_amber_outlined),
                    ),
                  ),
                ),
                SizedBox(
                  width: 420,
                  child: TextField(
                    controller: titleController,
                    decoration: const InputDecoration(labelText: 'Title'),
                  ),
                ),
              ],
            ),
            const SizedBox(height: 12),
            TextField(
              controller: detailController,
              decoration: const InputDecoration(labelText: 'Detail'),
              maxLines: 2,
            ),
            const SizedBox(height: 12),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              crossAxisAlignment: WrapCrossAlignment.center,
              children: [
                OutlinedButton.icon(
                  onPressed: onPickCamera,
                  icon: const Icon(Icons.photo_camera_outlined),
                  label: const Text('Camera'),
                ),
                OutlinedButton.icon(
                  onPressed: onPickGallery,
                  icon: const Icon(Icons.photo_library_outlined),
                  label: const Text('Gallery'),
                ),
                if (attachment != null)
                  InputChip(
                    avatar: const Icon(Icons.attachment_outlined),
                    label: Text(_attachmentName(attachment!)),
                    onDeleted: onClearAttachment,
                  ),
                FilledButton.icon(
                  onPressed: onCreate,
                  icon: loading
                      ? const SizedBox.square(
                          dimension: 16,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        )
                      : const Icon(Icons.add_task_outlined),
                  label: const Text('Create'),
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

class _TaskList extends StatelessWidget {
  const _TaskList({
    required this.tasks,
    required this.selectedTaskId,
    required this.onOpen,
  });

  final List<ManagerTask> tasks;
  final String? selectedTaskId;
  final ValueChanged<ManagerTask>? onOpen;

  @override
  Widget build(BuildContext context) {
    return DecoratedBox(
      decoration: BoxDecoration(
        border: Border.all(color: Theme.of(context).dividerColor),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text('Tasks', style: Theme.of(context).textTheme.titleLarge),
            const SizedBox(height: 8),
            if (tasks.isEmpty)
              const Padding(
                padding: EdgeInsets.symmetric(vertical: 20),
                child: Text('No tasks'),
              )
            else
              ...tasks.map(
                (task) => Card(
                  elevation: 0,
                  color: task.id == selectedTaskId
                      ? Theme.of(context).colorScheme.secondaryContainer
                      : Theme.of(context).colorScheme.surface,
                  shape: RoundedRectangleBorder(
                    side: BorderSide(color: Theme.of(context).dividerColor),
                    borderRadius: BorderRadius.circular(8),
                  ),
                  child: ListTile(
                    title: Text(task.title),
                    subtitle: Text(
                      '${task.status} - ${task.outletId} - ${task.assigneeStaffId}',
                    ),
                    trailing: const Icon(Icons.chevron_right),
                    onTap: onOpen == null ? null : () => onOpen!.call(task),
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

class _TaskDetailPanel extends StatelessWidget {
  const _TaskDetailPanel({
    required this.task,
    required this.onComplete,
    required this.onCancel,
  });

  final ManagerTask? task;
  final VoidCallback? onComplete;
  final VoidCallback? onCancel;

  @override
  Widget build(BuildContext context) {
    final task = this.task;
    return DecoratedBox(
      decoration: BoxDecoration(
        border: Border.all(color: Theme.of(context).dividerColor),
        borderRadius: BorderRadius.circular(8),
      ),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: task == null
            ? const Text('Select a task')
            : Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    task.title,
                    style: Theme.of(context).textTheme.titleLarge,
                  ),
                  const SizedBox(height: 8),
                  Text(task.detail),
                  const SizedBox(height: 12),
                  Wrap(
                    spacing: 8,
                    runSpacing: 8,
                    children: [
                      Chip(label: Text(task.status)),
                      Chip(label: Text('Outlet ${task.outletId}')),
                      if (task.alertId != null)
                        Chip(label: Text('Alert ${task.alertId}')),
                      if (task.attachment != null)
                        Chip(label: Text('Photo ${task.attachment!.filename}')),
                    ],
                  ),
                  const SizedBox(height: 12),
                  Wrap(
                    spacing: 8,
                    runSpacing: 8,
                    children: [
                      FilledButton.icon(
                        onPressed: task.status == 'OPEN' ? onComplete : null,
                        icon: const Icon(Icons.done_outlined),
                        label: const Text('Complete'),
                      ),
                      OutlinedButton.icon(
                        onPressed: task.status == 'OPEN' ? onCancel : null,
                        icon: const Icon(Icons.cancel_outlined),
                        label: const Text('Cancel'),
                      ),
                    ],
                  ),
                ],
              ),
      ),
    );
  }
}

class _InfoBanner extends StatelessWidget {
  const _InfoBanner({required this.message});

  final String message;

  @override
  Widget build(BuildContext context) {
    return Material(
      color: Theme.of(context).colorScheme.secondaryContainer,
      borderRadius: BorderRadius.circular(8),
      child: Padding(padding: const EdgeInsets.all(12), child: Text(message)),
    );
  }
}

class _ErrorBanner extends StatelessWidget {
  const _ErrorBanner({required this.message});

  final String message;

  @override
  Widget build(BuildContext context) {
    return Material(
      color: Theme.of(context).colorScheme.errorContainer,
      borderRadius: BorderRadius.circular(8),
      child: Padding(padding: const EdgeInsets.all(12), child: Text(message)),
    );
  }
}

String _attachmentName(XFile attachment) {
  if (attachment.name.trim().isNotEmpty) {
    return attachment.name.trim();
  }
  final normalized = attachment.path.replaceAll('\\', '/');
  return normalized.split('/').last;
}
