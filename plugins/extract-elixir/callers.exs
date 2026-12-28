defmodule Cartographer.ElixirCallers do
  @moduledoc """
  The calls no function body shows: a framework's callbacks, module-level
  code, quotes, router forms, `{Mod, :fun, args}` and the places that may
  call a function by a name known only at runtime. With them, a function
  without a caller is one nobody calls. See docs/facts-format.md.
  """

  # Callbacks of libraries whose modules often leave out @impl. A behaviour
  # of Elixir or OTP is asked for its own; any other library may call any
  # function of a module that uses it.
  @callbacks %{
    "Plug" => ~w(init/1 call/2),
    "Phoenix.Controller" => ~w(init/1 call/2 action/2),
    "Phoenix.Endpoint" => ~w(init/2 call/2),
    "Phoenix.Router" => ~w(init/1 call/2),
    "Phoenix.LiveView" =>
      ~w(mount/3 handle_params/3 render/1 handle_event/3 handle_info/2 handle_call/3 handle_cast/2 handle_async/3 terminate/2),
    "Phoenix.LiveComponent" => ~w(mount/1 update/2 update_many/1 render/1 handle_event/3 handle_async/3),
    "Phoenix.Channel" => ~w(join/3 handle_in/3 handle_out/3 handle_info/2 handle_call/3 handle_cast/2 terminate/2),
    "Oban.Worker" => ~w(perform/1 new/2 backoff/1 timeout/1),
    "Ecto.Migration" => ~w(up/0 down/0 change/0 after_begin/0 before_commit/0),
    # Their `use` calls nothing back.
    "Boundary" => [],
    "Ecto.Schema" => [],
    "Gettext" => [],
    "Phoenix.Component" => [],
    "Phoenix.Template" => [],
    "Phoenix.VerifiedRoutes" => []
  }
  # What a framework calls on a module it is handed: a supervisor's child, a
  # plug, an on_mount hook, a view (`render_errors` in config).
  @handed ~w(child_spec start_link on_mount init call render)
  @public ~w(def defmacro defdelegate)

  @doc """
  `{calls, top_functions, notes}`, from the parsed sources
  and the document's `:modules` and `:functions`. `:outside` are the
  module-level and quoted calls that name a function here, `:called` what the
  function bodies call, `:entrypoints` the settings' patterns, `:root` the
  repository and `:test?` whether a path is test code.
  """
  def calls(parsed, %{functions: functions, test?: test?} = given) do
    # Each function by what a call names: its module, name and arities.
    by_name = Enum.group_by(functions, &{module(&1), &1.name})
    find = fn module, name, min ->
      for f <- Map.get(by_name, {module, name}, []), f.arity >= min, do: f
    end

    exact = fn module, name, arity ->
      Enum.find(Map.get(by_name, {module, name}, []), &(arity in &1.min_arity..&1.arity))
    end

    values = MapSet.new(parsed.values)

    behaviours = behaviours(parsed, given.modules)

    entries = for e <- given.entrypoints, do: {e, Enum.filter(functions, &entry?(e, &1))}

    known =
      for(
        c <- given.outside,
        f = exact.(c.module, c.name, c.arity),
        do: call(c.from, f, c.kind, if(c.quoted, do: "heuristic", else: "precise"), c.file, c.line)
      ) ++
        callbacks(functions, values, MapSet.new(parsed.impls), behaviours) ++
        for(r <- parsed.routed, n <- r.names, f <- find.(r.module, n, 0), do: call(r.from, f, "route", "precise", r.file, r.line)) ++
        for(m <- parsed.mfas, f <- find.(m.module, m.name, m.min), do: call(m.from, f, "mfa", "heuristic", m.file, m.name)) ++
        for({_, fs} <- entries, f <- fs, do: call(top(f), f, "entry", "precise", f.file, f.line))

    live =
      for({to, file} <- given.called, not test?.(file), id = id(to, exact), into: MapSet.new(), do: id)
      |> MapSet.union(for c <- known, c.from != c.to, not test?.(c.file), into: MapSet.new(), do: c.to)

    # A LiveView's hooks and plugs get the module the router names.
    handed = for r <- parsed.routed, into: values, do: r.module

    {in_handed, others} =
      functions
      |> Enum.filter(&(&1.kind in @public and not MapSet.member?(live, &1.id) and not test?.(&1.file)))
      |> Enum.split_with(&MapSet.member?(handed, module(&1)))

    possible = possible(parsed, in_handed, test?)
    named = MapSet.new(possible, & &1.to)
    unnamed = Enum.reject(in_handed, &MapSet.member?(named, &1.id))
    calls = located(known ++ possible ++ by_library(others ++ unnamed, behaviours), functions, given.root)
    tops = tops(calls, Map.new(given.modules, &{&1.id, &1}))

    notes =
      for {e, []} <- entries,
          do: %{kind: "entrypoint_not_found", message: "entrypoints: #{e} matches no function"}

    {calls, tops, notes}
  end

  defp module(f), do: f.module |> String.split(":", parts: 2) |> List.last()
  defp id({module, name, arity}, exact), do: with(%{id: id} <- exact.(module, name, arity), do: id)
  defp id(id, _exact), do: id

  # With `to`: the core keeps a call's own precision only when its id is given.
  defp call(from, f, kind, precision, file, line) do
    target = %{module: module(f), name: f.name, arity: f.arity}
    %{from: from, to: f.id, target: target, kind: kind, precision: precision, file: file, line: line}
  end

  # `Mod.fun`, `Mod.fun/2` or `Mod.prefix*`: something outside the code calls it.
  defp entry?(pattern, f) do
    name = "#{module(f)}.#{f.name}"

    case String.split(pattern, "*") do
      [prefix, ""] -> f.kind in @public and String.starts_with?(name, prefix) and String.starts_with?(prefix, module(f) <> ".")
      _ -> pattern == name or Enum.any?(f.min_arity..f.arity, &(pattern == "#{name}/#{&1}"))
    end
  end

  # --- callbacks --------------------------------------------------------------

  # What each module uses or names as a behaviour, with the functions that
  # one calls on it; nil: unknown.
  defp behaviours(parsed, modules) do
    own = Enum.group_by(parsed.callbacks, &elem(&1, 0), fn {_, name, arity} -> "#{name}/#{arity}" end)
    own = Map.merge(Map.new(modules, &{&1.name, []}), own)
    uses = parsed.behaviours ++ for(u <- parsed.uses, do: %{u | use: used(u)})

    # Worked out once per behaviour: most are used by many modules.
    callbacks = for b <- uses |> Enum.map(& &1.use) |> Enum.uniq(), into: %{}, do: {b, own[b] || @callbacks[b] || runtime(b)}
    Enum.group_by(uses, & &1.module, &Map.put(&1, :callbacks, callbacks[&1.use]))
  end

  defp callbacks(functions, values, impls, behaviours) do
    for f <- functions,
        f.kind in @public,
        m = module(f),
        MapSet.member?(impls, f.id) or String.starts_with?(f.name, "__") or
          (f.name in @handed and MapSet.member?(values, m)) or
          Enum.any?(Map.get(behaviours, m, []), &expected?(&1.callbacks || [], f)),
        do: call(top(f), f, "callback", "precise", f.file, f.line)
  end

  defp expected?(callbacks, f), do: Enum.any?(f.min_arity..f.arity, &("#{f.name}/#{&1}" in callbacks))

  # `use ShopWeb, :live_view` of a helper this repository doesn't define.
  defp used(%{kind: "live_view"}), do: "Phoenix.LiveView"
  defp used(%{kind: "live_component"}), do: "Phoenix.LiveComponent"
  defp used(%{use: module}), do: module

  defp runtime(":" <> erlang), do: runtime_callbacks(erlang)
  defp runtime(name), do: runtime_callbacks("Elixir." <> name)

  defp runtime_callbacks(name) do
    # One atom per behaviour a project names: Mix.Task has none until loaded.
    module = String.to_atom(name)

    cond do
      not Code.ensure_loaded?(module) -> nil
      function_exported?(module, :behaviour_info, 1) -> for {n, a} <- module.behaviour_info(:callbacks), do: "#{n}/#{a}"
      true -> []
    end
  end

  # --- possible calls ----------------------------------------------------------

  # A function nothing calls whose module is handed around, and whose name
  # is written as an atom or called on a value (`mod.words()`): that place
  # may call it. Code that isn't a test comes first.
  defp possible(parsed, uncalled, test?) do
    wanted = MapSet.new(uncalled, & &1.name)

    named =
      for(n <- parsed.names, MapSet.member?(wanted, n.name), do: {n.from, n.file, n.name})
      |> Enum.uniq()
      |> Enum.sort_by(fn {_, file, _} -> test?.(file) end)
      |> Enum.group_by(&elem(&1, 2))

    dynamic =
      for c <- parsed.calls ++ parsed.outside, c.kind == "dynamic", MapSet.member?(wanted, c.name), into: %{} do
        {{c.name, c.arity}, {c.from, c.file, c.line}}
      end

    for f <- uncalled,
        # A function that writes its own name doesn't call itself by that.
        others = Enum.reject(Map.get(named, f.name, []), &(elem(&1, 0) == f.id)),
        {from, file, line} <- [Enum.find_value(f.min_arity..f.arity, &dynamic[{f.name, &1}]) || List.first(others)],
        do: call(from, f, "possible", "candidate", file, line)
  end

  # A library this reader doesn't know may call any function of a module that
  # uses it: the place is the `use`.
  defp by_library(uncalled, behaviours) do
    for f <- uncalled,
        %{file: file, line: line} <- [Enum.find(Map.get(behaviours, module(f), []), &(&1.callbacks == nil))],
        do: call(top(f), f, "possible", "candidate", file, line)
  end

  # --- lines and module-level functions -----------------------------------------

  # An atom has no line in the syntax tree: a call that has its name instead
  # gets the first line that writes it, from where its function starts.
  defp located(calls, functions, root) do
    starts = Map.new(functions, &{&1.id, &1.line})
    files = for c <- calls, is_binary(c.line), uniq: true, do: c.file

    lines =
      Map.new(files, fn file ->
        {file, root |> Path.join(file) |> File.read!() |> String.split("\n") |> Enum.with_index(1)}
      end)

    calls
    |> Enum.map(fn
      %{line: name} = c when is_binary(name) ->
        start = Map.get(starts, c.from, 1)
        written = ~r/:"?#{Regex.escape(name)}\b|\b#{Regex.escape(name)}"?:/
        %{c | line: Enum.find_value(lines[c.file], start, fn {text, l} -> l >= start and text =~ written && l end)}

      c ->
        c
    end)
    |> Enum.uniq()
    |> Enum.sort_by(&{&1.file, &1.line, &1.from, &1.to, &1.kind})
  end

  defp top(f), do: "#{f.module}.(top)/0"

  # `Mod.(top)/0` for each module whose own code calls something, and
  # `path.(top)/0`, in no module and so named with its path, for a file's.
  defp tops(calls, modules) do
    for id <- calls |> Enum.map(& &1.from) |> Enum.uniq() |> Enum.sort(), String.ends_with?(id, ".(top)/0") do
      owner = String.replace_suffix(id, ".(top)/0", "")
      top = %{id: id, name: "(top)", arity: 0, min_arity: 0, kind: "top"}

      case modules do
        %{^owner => m} -> Map.merge(top, %{module: owner, file: m.file, line: m.line, clauses: [m.line]})
        _ ->
          [_, file] = String.split(owner, ":", parts: 2)
          Map.merge(top, %{name: file <> ".(top)", file: file, line: 1, clauses: [1]})
      end
    end
  end
end
